// Package replica copies the database to the storage with Litestream, and reads back what arrived. What it proves rests
// on the bytes that the storage returned, and never on a file that the writer or Litestream has on this machine
// (persistence-and-durability.md, "Incremental remote verification").
package replica

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	mu    sync.Mutex
	ended chan struct{} // closed when the program is not running
	stop  context.CancelFunc
}

// Listen is where the door stands: an address that only this host, or this container, can reach.
func Listen() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// Start opens the door, and starts Litestream.
func Start(ctx context.Context, s Setup) (*Litestream, error) {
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
	if err := l.run(ctx); err != nil {
		return nil, errors.Join(err, l.Stop())
	}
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

// run starts the program, unless it is running, and waits until it listens.
func (l *Litestream) run(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, l.Wait)
	defer cancel()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended != nil {
		select {
		case <-l.ended:
		default:
			return nil
		}
	}
	// At every start: the file can have changed since the last one.
	if got, err := digest(l.Program); err != nil || got != l.SHA256 {
		return fmt.Errorf("the Litestream program's SHA-256 is %q, not the approved %s (%v)", got, l.SHA256, err)
	}
	if err := os.Remove(l.socket()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	life, stop := context.WithCancel(context.Background())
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
		stop()
		return err
	}
	l.ended, l.stop = ended, stop
	for {
		if c, err := net.Dial("unix", l.socket()); err == nil {
			return c.Close()
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ended:
			return errors.New("Litestream ended at its start")
		case <-ctx.Done(): // it hangs, so the next call starts another
			stop()
			<-ended
			return ctx.Err()
		}
	}
}

// Stop ends the program and closes the door.
func (l *Litestream) Stop() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended != nil {
		l.stop()
		<-l.ended
	}
	return l.door.Close()
}
