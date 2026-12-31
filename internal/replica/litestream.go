// Package replica copies the database to the storage with Litestream, and reads back what arrived. What it proves rests
// on the bytes that the storage returned, and never on a file that the writer or Litestream has on this machine
// (persistence-and-durability.md, "Incremental remote verification").
package replica

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Pinned is the SHA-256 of the one Litestream program that is run (P4): release 0.5.20 for Linux on x86-64. A test
// compares it with the source register.
const Pinned = "0ca229bea9eded73f715375a2785041e4a5d588860a12c44dd5a0901bcfe5e8c"

// config is the same for every database, so its digest says how Litestream was set up. It deletes nothing: the transport
// would refuse. An object is sent in one part, as the transport takes no other, and is signed.
const config = `socket:
  enabled: true
  path: "${PRIFLY_SOCKET}"
retention:
  enabled: false
dbs:
  - path: "${PRIFLY_DATABASE}"
    replica:
      type: s3
      bucket: "${PRIFLY_BUCKET}"
      path: "${PRIFLY_PREFIX}"
      endpoint: "${PRIFLY_DOOR}"
      region: auto
      force-path-style: true
      sign-payload: true
      part-size: 256MiB
      concurrency: 2
`

// Settings returns the approved settings and their digest.
func Settings() (text, digest string) { return config, sum(config) }

func sum(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }

// digest is the SHA-256 of a file.
func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

// Digests are of the program, compared at each start, and of the settings that it runs with.
func (l *Litestream) Digests() (program, config string) { return l.SHA256, sum(l.Config) }

// Setup is what Litestream runs with.
type Setup struct {
	Program  string // its file
	SHA256   string // Pinned, but for tests
	Dir      string // of its settings and its socket. The path must be short
	Database string
	Bucket   string
	Prefix   string // of the lineage in the bucket. It ends in "/"
	Door     http.Handler
	Client   string // who it is at the door
	Config   string // empty: the approved settings. A test's own have another digest
	Secret   string // for the door alone. It is never the storage's key
	Log      io.Writer
	Wait     time.Duration // the most that a start or a sync takes. 0: 100 s
}

// Litestream is the running program, and the door through which alone it reaches the storage.
type Litestream struct {
	Setup
	door *http.Server
	at   string // the door's address
	last atomic.Uint64

	mu      sync.Mutex
	ended   chan struct{} // closed when the program is not running
	stop    func()        // ends this program and waits until it has
	stopped bool
}

// Listen is where the door stands: an address that only this host, or this container, can reach.
func Listen() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// Start opens the door, and starts Litestream.
func Start(ctx context.Context, s Setup) (*Litestream, error) {
	l, err := Open(s)
	if err != nil {
		return nil, err
	}
	if _, err := l.run(ctx); err != nil {
		return nil, errors.Join(err, l.Stop())
	}
	return l, nil
}

// Open opens the door alone. Without a Sync nothing is copied to the storage, and the database need not be there: a
// recovery plans and makes its restores so.
func Open(s Setup) (*Litestream, error) {
	if s.Config == "" {
		s.Config = config
	}
	if s.Wait == 0 {
		s.Wait = 100 * time.Second
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "litestream.yml"), []byte(s.Config), 0o600); err != nil {
		return nil, err
	}
	door, err := Listen()
	if err != nil {
		return nil, err
	}
	l := &Litestream{Setup: s, door: &http.Server{Handler: s.Door, ReadHeaderTimeout: time.Minute}, at: "http://" + door.Addr().String()}
	go l.door.Serve(door)
	return l, nil
}

func (l *Litestream) socket() string { return filepath.Join(l.Dir, "l.sock") }

func (l *Litestream) command(ctx context.Context, client, verb string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, l.Program, append([]string{verb, "-config", filepath.Join(l.Dir, "litestream.yml")}, args...)...)
	c.Dir, c.Stderr = l.Dir, l.Log
	// It gets nothing else of this process's environment: a key there would come before the door's.
	c.Env = []string{"HOME=" + l.Dir, "PRIFLY_SOCKET=" + l.socket(), "PRIFLY_DATABASE=" + l.Database, "PRIFLY_BUCKET=" + l.Bucket, "PRIFLY_PREFIX=" + strings.TrimSuffix(l.Prefix, "/"),
		"PRIFLY_DOOR=" + l.at, "LITESTREAM_ACCESS_KEY_ID=" + client, "LITESTREAM_SECRET_ACCESS_KEY=" + l.Secret}
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return c
}

// approved compares the program at every start: the file can have changed since the last one.
func (l *Litestream) approved() error {
	if got, err := digest(l.Program); err != nil || got != l.SHA256 {
		return fmt.Errorf("the Litestream program's SHA-256 is %q, not the approved %s (%v)", got, l.SHA256, err)
	}
	return nil
}

// run starts the program, unless it is running, and waits until it listens. It returns what stops that program alone,
// and none that is started later.
func (l *Litestream) run(ctx context.Context) (stop func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, l.Wait)
	defer cancel()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended != nil {
		select {
		case <-l.ended:
		default:
			return l.stop, nil
		}
	}
	if l.stopped {
		return nil, errors.New("Litestream was stopped, and its door is closed")
	}
	if err := l.approved(); err != nil {
		return nil, err
	}
	if err := os.Remove(l.socket()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	life, end := context.WithCancel(context.Background())
	c := l.command(life, l.Client, "replicate")
	c.Stdout = l.Log
	started, ended := make(chan error), make(chan struct{})
	go func() {
		runtime.LockOSThread() // the kernel ends the program with the thread that started it
		err := c.Start()
		if started <- err; err == nil {
			c.Wait()
		}
		close(ended)
	}()
	if err := <-started; err != nil {
		end()
		return nil, err
	}
	l.ended, l.stop = ended, func() { end(); <-ended }
	for {
		if c, err := net.Dial("unix", l.socket()); err == nil {
			return l.stop, c.Close()
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ended:
			return nil, errors.New("Litestream ended at its start")
		case <-ctx.Done(): // it hangs, so the next call starts another
			l.stop()
			return nil, ctx.Err()
		}
	}
}

// Stop ends the program and closes the door. A later sync is an error, and starts nothing.
func (l *Litestream) Stop() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopped = true
	if l.ended != nil {
		l.stop()
	}
	return l.door.Close()
}

// Sync has everything that is committed copied to the storage, and returns the position that is stored then. That is the
// one Litestream reports at the end, and it may be past the one that was expected. A program that has ended is started
// again first. After an error nothing is known, and it may be asked again.
func (l *Litestream) Sync(ctx context.Context) (uint64, error) {
	stop, err := l.run(ctx)
	if err != nil {
		return 0, err
	}
	body, err := json.Marshal(map[string]any{"path": l.Database, "wait": true, "timeout": l.Wait / time.Second})
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequestWithContext(ctx, "POST", "http://litestream/sync", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	t := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", l.socket())
	}}
	resp, err := (&http.Client{Transport: t, Timeout: l.Wait + l.Wait/10}).Do(r)
	var answer []byte
	if err == nil {
		defer resp.Body.Close()
		answer, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	}
	if err != nil {
		if ctx.Err() == nil { // it ended or hangs, so the next call starts another, if none has yet
			stop()
		}
		return 0, err
	}
	var a struct {
		TXID       uint64 `json:"txid"`
		Replicated uint64 `json:"replicated_txid"`
		Error      string `json:"error"`
	}
	if err := json.Unmarshal(answer, &a); err != nil || resp.StatusCode != http.StatusOK || a.Error != "" {
		return 0, fmt.Errorf("Litestream's sync: status %d, %q, %v", resp.StatusCode, a.Error, err)
	} else if a.TXID == 0 || a.Replicated < a.TXID {
		return 0, fmt.Errorf("Litestream's sync ended at position %d of %d", a.Replicated, a.TXID)
	}
	return a.Replicated, nil
}

// Plan is what a stock restore of position at would read: the number of files. Litestream lists the replica for it as
// client, and each page of the lists is one more request, which client's account shows.
// Only ctx limits how long it takes.
func (l *Litestream) Plan(ctx context.Context, client string, at uint64) (files int, err error) {
	parts, err := l.Files(ctx, client, at)
	return len(parts), err
}

// Files is a Plan's files. It is ErrMismatch if the storage lacks files for the position.
func (l *Litestream) Files(ctx context.Context, client string, at uint64) ([]Part, error) {
	var out, why bytes.Buffer
	c := l.command(ctx, client, "restore", "-dry-run", "-json", "-txid", fmt.Sprintf("%016x", at), "-o", filepath.Join(l.Dir, "plan.db"), l.Database)
	c.Stdout, c.Stderr = &out, &why
	if err := l.approved(); err != nil {
		return nil, err
	}
	if err := c.Run(); err != nil {
		if strings.Contains(why.String(), lacks) {
			err = ErrMismatch
		}
		return nil, fmt.Errorf("Litestream's restore plan: %w: %.500s", err, why.String())
	}
	var plan struct {
		Max   string `json:"max_txid"`
		Files []Part `json:"files"`
	}
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || len(plan.Files) == 0 || plan.Max != fmt.Sprintf("%016x", at) {
		return nil, fmt.Errorf("Litestream's restore plan: %d files to position %q, not %016x (%v)", len(plan.Files), plan.Max, at, err)
	}
	last := uint64(0)
	for _, p := range plan.Files {
		if p.Level != snapshots {
			continue
		} else if _, err := fmt.Sscanf(p.Name, "%16x-%16x.ltx", new(uint64), &last); err != nil {
			return nil, fmt.Errorf("Litestream's restore plan: a snapshot named %q: %w", p.Name, err)
		}
	}
	l.last.Store(last)
	return plan.Files, nil
}

// snapshots is the level of the files that hold the whole database.
const snapshots = 9

// Snapshot is the position of the snapshot that the last plan starts from, or 0 if that starts from the first file.
func (l *Litestream) Snapshot() uint64 { return l.last.Load() }

// Restore has Litestream restore position at to a new file, which nothing has checked yet. It reads as client.
// Only ctx limits how long it takes.
func (l *Litestream) Restore(ctx context.Context, client string, at uint64, path string) error {
	c := l.command(ctx, client, "restore", "-txid", fmt.Sprintf("%016x", at), "-o", path, l.Database)
	if err := l.approved(); err != nil {
		return err
	}
	if err := c.Run(); err != nil {
		return fmt.Errorf("Litestream's restore: %w", err)
	}
	return nil
}
