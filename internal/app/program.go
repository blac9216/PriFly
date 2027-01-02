//go:build linux

package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/blac9216/PriFly/internal/api"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/owner"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/recovery"
	"github.com/blac9216/PriFly/internal/storage"
)

// Record is the coordination record's name in the storage.
const Record = "coordination.json"

// Lineages, Artifacts and Manifests are before the names of a Factory's other files there.
const Lineages, Artifacts, Manifests = "db/", "artifacts/", "roots/"

// Program is priflyd. It always starts not active: it only reads, and says what is missing. It is active once
// the published record says that the Factory's active generation is this machine's own, and what that one left is published.
type Program struct {
	Settings
	Log   func(string)
	Every time.Duration // the longest between two reads of the record while it isn't active. The shortest is a tenth of it

	lock    *os.File
	name    string // of this run, new at every start
	owner   atomic.Pointer[owner.Server]
	work    atomic.Pointer[api.Server]
	sockets []net.Listener
	mu      sync.Mutex
	why     owner.Status
	kept    owner.Status // why this generation's local state can't be taken up. It stays so until another start
	active  *active
	ask     chan struct{} // the owner wants to know now
	stop    context.CancelFunc
	done    chan struct{}
}

// wait is the longest that a caller waits for its request to arrive, and then for its outcome. The door for work
// takes it up to three times, with the reply, and "prifly bundle import" waits 2 minutes in all: so it stays under 40 seconds.
const wait = 30 * time.Second

// Start takes the local state for itself, opens both sockets, and returns. The rest goes on beside it.
func (p *Program) Start() (err error) {
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return err
	}
	if p.lock, err = os.OpenFile(filepath.Join(p.Dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return err
	}
	if err := syscall.Flock(int(p.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Join(fmt.Errorf("another priflyd uses %s: %w", p.Dir, err), p.lock.Close())
	}
	p.name, p.ask, p.done = "adp_"+random(), make(chan struct{}, 1), make(chan struct{})
	p.rest(owner.Status{State: owner.Starting, Why: "PriFly has just started.", Next: "Nothing: it reads the storage now."})
	for _, s := range []struct {
		path   string
		answer func(net.Conn)
	}{{p.Owner, func(c net.Conn) { p.owner.Load().Answer(c) }}, {p.Work, func(c net.Conn) { p.work.Load().Answer(c) }}} {
		if old, err := os.Lstat(s.path); err == nil && old.Mode().Type() != os.ModeSocket {
			return errors.Join(fmt.Errorf("%s is there, and is no socket", s.path), p.close())
		} else if err == nil {
			if c, err := net.Dial("unix", s.path); err == nil {
				return errors.Join(fmt.Errorf("another program listens at %s", s.path), c.Close(), p.close())
			} else if !errors.Is(err, syscall.ECONNREFUSED) { // only that says that nobody is there, as after a run that was killed
				return errors.Join(fmt.Errorf("another program may use %s: %w", s.path, err), p.close())
			} else if err := os.Remove(s.path); err != nil {
				return errors.Join(err, p.close())
			}
		}
		l, err := net.Listen("unix", s.path)
		if err != nil {
			return errors.Join(err, p.close())
		}
		if err := os.Chmod(s.path, 0o666); err != nil { // each request's user is checked
			return errors.Join(err, l.Close(), p.close())
		}
		p.sockets = append(p.sockets, l)
		go launcher.Serve(l, s.answer)
	}
	ctx, stop := context.WithCancel(context.Background())
	p.stop = stop
	go p.run(ctx)
	return nil
}

func (p *Program) close() error { return errors.Join(p.deaf(), p.lock.Close()) }

// deaf closes both sockets, which also takes their files away.
func (p *Program) deaf() (err error) {
	for _, l := range p.sockets {
		err = errors.Join(err, l.Close())
	}
	return err
}

// Stop takes no more requests, and ends the program. If that takes too long, the local state stays taken until the process ends.
func (p *Program) Stop(ctx context.Context) error {
	err := p.deaf()
	p.stop()
	select {
	case <-p.done:
		return errors.Join(err, p.lock.Close())
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

// rest makes the program not active, for this reason. Everything but the question for the status is refused.
func (p *Program) rest(s owner.Status) {
	p.mu.Lock()
	changed := p.why.State != s.State || p.why.Why != s.Why && s.State != owner.Unreachable // whose reason may name another port each time
	p.why, p.active = s, nil
	p.mu.Unlock()
	refuse := func() string { s := p.Status(); return "PriFly isn't active: " + s.Why }
	p.owner.Store(&owner.Server{User: p.User, Actor: p.OwnerActor, Wait: wait, Status: p.look, Refuse: refuse})
	p.work.Store(&api.Server{Actors: p.Actors, Folder: p.Dir, Wait: wait, Refuse: refuse})
	if changed {
		p.Log(s.State + ": " + s.Why)
	}
}

// Status is what is known now. It is provisional.
func (p *Program) Status() owner.Status {
	p.mu.Lock()
	s, a := p.why, p.active
	p.mu.Unlock()
	if a != nil {
		return a.status()
	}
	return s
}

// look is Status for the owner. It has the storage asked again as soon as the shortest interval is over.
func (p *Program) look(context.Context) owner.Status {
	select {
	case p.ask <- struct{}{}:
	default: // that was asked already
	}
	return p.Status()
}

// run reads the record again and again.
func (p *Program) run(ctx context.Context) {
	defer close(p.done)
	for pause := p.Every / 10; ctx.Err() == nil; pause = min(2*pause, p.Every) {
		shown, key, s := p.read(ctx)
		if s.State == "" {
			pause = p.Every / 10
			if s = p.be(ctx, shown, key); s.State != owner.NotOurs { // that one is over, and nothing is wrong with it
				p.kept = s
			}
		}
		if ctx.Err() != nil { // what was read says nothing then
			return
		}
		p.rest(s)
		select {
		case <-ctx.Done():
		case <-time.After(p.Every / 10):
		}
		select {
		case <-ctx.Done():
		case <-p.ask:
		case <-time.After(pause - p.Every/10):
		}
	}
}

// read finds out if this machine's generation is active, and gives no state if it is. If not, it says why, and takes no reason for
// another. It changes nothing.
func (p *Program) read(ctx context.Context) (*publication.Coordination, r2transport.Key, owner.Status) {
	key, err := secret(p.Key)
	if err != nil {
		return nil, key, owner.Status{State: owner.NoSecrets, Why: "it can't read the storage's key: " + err.Error(), Next: "Put the key into " + p.Key + ". PriFly goes on by itself then."}
	}
	via := &http.Transport{}
	defer via.CloseIdleConnections()
	t := p.only(key, via)
	ctx, end := context.WithTimeout(ctx, wait)
	defer end()
	shown, _, err := publication.ReadRecord(ctx, t.For(publication.CoordinationClient), Record)
	if errors.Is(err, storage.ErrMissing) { // a bucket that isn't there answers so too, and only its list tells them apart
		var files bool
		if files, err = Files(ctx, t); err == nil {
			local, err := os.ReadDir(p.Dir)
			if err != nil {
				return nil, key, owner.Status{State: owner.Broken, Why: "the local state can't be read: " + err.Error(), Next: "Repair the folder " + p.Dir + ". PriFly goes on by itself then."}
			} else if files || slices.ContainsFunc(local, func(d os.DirEntry) bool { return strings.HasPrefix(d.Name(), "generation-") }) { // whatever is in it
				return nil, key, owner.Status{State: owner.Hold, Why: "the storage has no Factory's record, but there are files of one there or on this machine.", Next: "Find out who removed " + Record + ", or correct the bucket in the settings. Don't make a new Factory."}
			}
			return nil, key, owner.Status{State: owner.NoFactory, Why: "the storage has no Factory.", Next: "Make one, or correct the bucket in the settings if there is one."}
		}
	}
	if errors.Is(err, publication.ErrRecord) {
		return nil, key, owner.Status{State: owner.Hold, Why: "the Factory's record can't be understood: " + err.Error(), Next: "Find out what changed it. PriFly reads it again by itself, and changes nothing."}
	} else if err != nil {
		return nil, key, owner.Status{State: owner.Unreachable, Why: "the storage can't be asked: " + err.Error(), Next: "PriFly asks again by itself. If the storage refuses the key, replace it."}
	}
	s := owner.Status{Factory: shown.Factory, Generation: shown.Generation, Sequence: shown.Sequence}
	const takeover = "If the other machine is lost, a takeover makes this one go on. It is yours alone to ask for."
	if _, err := os.Stat(p.database(shown.Generation)); p.Factory != "" && p.Factory != shown.Factory {
		s.State, s.Why, s.Next = owner.Another, fmt.Sprintf("the storage has the Factory %s, and this machine is set up for %s.", shown.Factory, p.Factory), "Correct the bucket or the Factory in the settings, and start PriFly again."
	} else if shown.Lifecycle != "ACTIVE" {
		s.State, s.Why, s.Next = owner.Initializing, fmt.Sprintf("generation %d is %s: a takeover began and hasn't ended.", shown.Generation, shown.Lifecycle), takeover
	} else if _, gone := os.Lstat(recovery.Local(p.Dir, shown.Generation)); errors.Is(gone, os.ErrNotExist) {
		s.State, s.Why, s.Next = owner.NotOurs, fmt.Sprintf("generation %d is active, and it isn't this machine's: there is no %s.", shown.Generation, recovery.Local(p.Dir, shown.Generation)), "If it should be there, correct the folder in the settings, and start PriFly again. "+takeover
	} else if err != nil {
		s.State, s.Why, s.Next = owner.Broken, "the local state can't be read: "+err.Error(), "Repair the folder "+p.Dir+". PriFly goes on by itself then."
	} else if p.kept.Factory == shown.Factory && p.kept.Generation == shown.Generation {
		s = p.kept
	}
	return shown, key, s
}

// Files says if the storage has a file of a Factory, its record aside. One is enough, so nothing more is asked for then. t has a
// client for each of the three folders, with its name. Anything else in the bucket is no sign of a Factory.
func Files(ctx context.Context, t *r2transport.Transport) (bool, error) {
	one := errors.New("one is there")
	for _, folder := range []string{Lineages, Artifacts, Manifests} {
		if err := t.List(ctx, folder, folder, func(string, int64) error { return one }); err == one {
			return true, nil
		} else if err != nil {
			return false, err
		}
	}
	return false, nil
}

// only is the way to the storage, for reading.
func (p *Program) only(key r2transport.Key, via *http.Transport) *r2transport.Transport {
	return p.transport(key, via, map[string]r2transport.Client{publication.CoordinationClient: {Prefix: Record}, Lineages: {Prefix: Lineages}, Artifacts: {Prefix: Artifacts}, Manifests: {Prefix: Manifests}},
		func(_ string, r r2transport.Request) (func(r2transport.Record), error) {
			if r.Method != http.MethodGet {
				return nil, errors.New("PriFly isn't active, and only reads") // no grant is open that could be charged
			}
			return func(r2transport.Record) {}, nil
		})
}

func (p *Program) transport(key r2transport.Key, via *http.Transport, clients map[string]r2transport.Client, charge func(string, r2transport.Request) (func(r2transport.Record), error)) *r2transport.Transport {
	at, _ := url.Parse(p.Storage) // Read has done that before
	return r2transport.New(r2transport.Transport{Storage: at, Bucket: p.Bucket, Region: p.Region, Key: key, Clients: clients, Charge: charge, Done: func(r2transport.Record) {}}, via)
}

func (p *Program) database(generation int64) string {
	return filepath.Join(recovery.Local(p.Dir, generation), "factory.db")
}

func random() string {
	var v [16]byte
	rand.Read(v[:]) // never fails
	return fmt.Sprintf("%x", v)
}
