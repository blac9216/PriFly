//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"modernc.org/sqlite"
	lib "modernc.org/sqlite/lib"

	"github.com/blac9216/PriFly/internal/owner"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/recovery"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// active is the program while the lane is open.
type active struct {
	p        *Program
	db       *store.DB
	copier   *replica.Litestream
	key      r2transport.Key
	meter    *r2transport.Meter
	grants   *publication.Grants
	planner  *publication.Planner
	auditor  *publication.Auditor
	frontier *publication.Frontier
	lane     *publication.Lane
	snapshot *query.Snapshot
	reader   *r2transport.Transport
	via      *http.Transport // the reader's

	mu     sync.Mutex
	shown  *publication.Coordination // until the frontier is open
	state  string                    // Starting, then Active
	unlike error                     // why a renewal or something beside the lane doesn't go on
	until  time.Time                 // when that is tried again. Zero: it isn't
}

const (
	takeover     = "Only a recovery from the published state helps, which is a takeover. It is yours alone to ask for."
	repair       = "Repair that, and start PriFly again."
	patience     = "Wait: PriFly tries again by itself. If something is held or not published yet, repair that while PriFly runs. Starting it again may leave only a takeover."
	otherVersion = "The local state may be sound, so don't take over for this. Start the PriFly that last ran here, or upgrade as its release says."
)

// stopped is why the local state can't be taken up: for good, or until the owner repairs something else.
func stopped(s owner.Status, what string, err error) owner.Status {
	s.State, s.Why, s.Next = owner.Broken, what+": "+err.Error(), repair
	engine := (*sqlite.Error)(nil)
	lost := errors.As(err, &engine) && slices.Contains([]int{lib.SQLITE_CORRUPT, lib.SQLITE_NOTADB}, engine.Code()&0xff)
	for _, e := range []error{errNotOurs, publication.ErrRecover, publication.ErrStopped, publication.ErrNoRestore, publication.ErrDamaged, publication.ErrBehind, replica.ErrMismatch} {
		lost = lost || errors.Is(err, e)
	}
	if lost {
		s.State, s.Next = owner.Hold, takeover
	} else if errors.Is(err, store.ErrVersion) {
		s.Next = otherVersion
	}
	return s
}

var errNotOurs = errors.New("the local database isn't the published one")

// be takes up what the last run left, and is active until ctx ends, or until another generation is. It returns why not.
func (p *Program) be(ctx context.Context, shown *publication.Coordination, key r2transport.Key) owner.Status {
	s := owner.Status{Factory: shown.Factory, Generation: shown.Generation, Sequence: shown.Sequence}
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	a := &active{p: p, shown: shown, state: owner.Starting, key: key, via: &http.Transport{}, meter: &r2transport.Meter{}}
	defer func() {
		if err := a.close(); err != nil {
			p.Log(err.Error())
		}
	}()
	restart, err := a.open(ctx)
	if err != nil {
		return stopped(s, "the local state can't be opened as the published one", err)
	}
	p.mu.Lock()
	p.active = a // for the status
	p.mu.Unlock()
	var beside sync.WaitGroup
	defer beside.Wait()
	defer end(nil)
	if err := a.take(ctx, end, restart, &beside); err != nil {
		return stopped(s, "what the last run left can't be taken up", err)
	}
	beside.Go(func() { a.grants.Run(ctx, a.lane) })
	beside.Go(func() { a.grants.Replan(ctx, a.planner.Due) })
	beside.Go(func() { a.auditor.Run(ctx) })
	a.mu.Lock()
	a.state = owner.Active
	a.mu.Unlock()
	p.Log("active: generation " + fmt.Sprint(s.Generation))
	<-ctx.Done()
	return owner.Status{State: owner.NotOurs, Factory: s.Factory, Generation: s.Generation, Sequence: s.Sequence, Why: fmt.Sprint(context.Cause(ctx)), Next: "PriFly reads the record again now."}
}

// open opens the database, the way to the storage and the copier. Nothing is sent: no grant is open.
func (a *active) open(ctx context.Context) (_ *publication.Restart, err error) {
	p, generation, lineage := a.p, a.shown.Generation, a.shown.Lineage
	dir, path := recovery.Local(p.Dir, generation), p.database(generation)
	if err := p.unmarked(a.shown); err != nil { // looked for before anything else is begun
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0) // if it can't be written, SQLite opens it for reading only and doesn't say so
	if err != nil {
		return nil, err
	}
	f.Close()
	if a.db, err = store.Open(ctx, path); err != nil {
		if engine, system := (*sqlite.Error)(nil), syscall.Errno(0); !errors.As(err, &engine) && !errors.As(err, &system) && !errors.Is(err, store.ErrVersion) { // what it holds isn't right
			err = fmt.Errorf("%w: %w", errNotOurs, err)
		}
		return nil, err
	} else if a.db.Factory() != a.shown.Factory {
		return nil, fmt.Errorf("%w: it is of the Factory %s", errNotOurs, a.db.Factory())
	}
	var last *store.Audit
	if err := a.db.Now(ctx, func(v *store.View) (err error) { last, err = v.LastAudit(ctx); return err }); err != nil {
		return nil, err
	}
	door := random()
	clients := map[string]r2transport.Client{publication.CoordinationClient: {Prefix: Record}}
	for _, c := range []string{publication.LitestreamClient, publication.SeedClient, publication.ReaderClient, publication.PlanClient, publication.AuditClient, publication.CompactionClient} {
		clients[c] = r2transport.Client{Secret: r2transport.Hide(door), Prefix: lineage}
	}
	prover := &publication.Prover{Local: a.db, Factory: a.shown.Factory, Meter: a.meter, Lineage: lineage, Published: a.published, Image: &replica.Image{Path: filepath.Join(dir, "image.db")}}
	a.reader = p.transport(a.key, a.via, clients, prover.Charge)
	a.planner = &publication.Planner{Position: func() uint64 { at, _, _ := a.published(); return at }, Meter: a.meter, Plan: func(ctx context.Context, client string, at uint64) (int, error) {
		return a.copier.Plan(ctx, client, at)
	}}
	a.grants = &publication.Grants{Adapter: &r2transport.Adapter{Name: p.name, Generation: generation}, Meter: a.meter, Actor: p.Actor, Bound: a.planner.Bound, Measure: a.planner.Measure,
		Clients: []string{publication.LitestreamClient, publication.CompactionClient}, OnHold: a.trouble}
	a.auditor = &publication.Auditor{Tickets: a.grants, Transport: a.reader, Meter: a.meter, Lineage: lineage, Dir: filepath.Join(dir, "audits"), Published: a.published, Reads: a.planner.Audit, Stored: a.stored}
	if err := errors.Join(os.MkdirAll(a.auditor.Dir, 0o700), a.auditor.Begin(last)); err != nil {
		return nil, err
	}
	short, err := os.MkdirTemp(p.Short, "ls")
	if err != nil {
		return nil, err
	}
	a.copier, err = replica.Start(ctx, replica.Setup{Program: p.Litestream, SHA256: replica.Pinned, Dir: short, Database: path, Bucket: p.Bucket, Prefix: lineage, Door: a.reader,
		Client: publication.LitestreamClient, Secret: door, Log: io.Discard})
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(short))
	}
	prover.Replica, prover.Reader, prover.Whole, prover.Restored, a.auditor.Replica, a.grants.Allow = a.copier, a.reader.For(publication.ReaderClient), a.planner.Whole, a.auditor.Restored, a.copier, a.auditor.Allow
	on := func(part *r2transport.Account) storage.Transport {
		a.meter.Use(publication.CoordinationClient, part)
		return a.auditor.Guard(a.reader.For(publication.CoordinationClient))
	}
	return &publication.Restart{Grants: a.grants, DB: a.db, Prover: prover, Dir: dir, Left: func(err error) { a.trouble(err, time.Time{}) }, Reread: a.auditor.Reread, Open: func(ctx context.Context, part *r2transport.Account) (*publication.Frontier, error) {
		f, err := publication.OpenFrontier(ctx, Record, generation, prover, on, part)
		if err == nil {
			a.mu.Lock()
			a.frontier = f
			a.mu.Unlock()
		}
		return f, err
	}}, nil
}

// plain fails if something is at path that isn't a plain file. Reading a pipe may never end.
func plain(path string) error {
	if i, err := os.Stat(path); err == nil && !i.Mode().IsRegular() {
		return errors.New(path + " isn't a plain file")
	}
	return nil
}

// unmarked fails if an audit found that what is published isn't what this machine has.
func (p *Program) unmarked(shown *publication.Coordination) error {
	a := &publication.Auditor{Dir: filepath.Join(recovery.Local(p.Dir, shown.Generation), "audits"), Published: func() (uint64, string, error) { return 0, "", nil }}
	if err := errors.Join(plain(filepath.Join(a.Dir, "mismatch")), plain(p.database(shown.Generation))); err != nil {
		return err
	} else if err := a.Begin(nil); err != nil {
		return err
	} else if err := a.Hold(); errors.Is(err, replica.ErrMismatch) {
		return err
	}
	return nil // a late audit is no reason yet
}

func (a *active) published() (uint64, string, error) {
	a.mu.Lock()
	f := a.frontier
	a.mu.Unlock()
	if f != nil {
		return f.Proven()
	}
	var at uint64
	_, err := fmt.Sscanf(a.shown.TXID, "%x", &at)
	if a.shown.Receipt == nil {
		return 0, "", errors.Join(err, errors.New("the record has no receipt"))
	}
	return at, a.shown.Receipt.Image, err
}

// stored is the last audit that is published. The lane alone asks, after a publication.
func (a *active) stored() (last *store.Audit, err error) {
	err = a.snapshot.Read(func(v *store.View) error { last, err = v.LastAudit(context.Background()); return err })
	return last, err
}

// trouble keeps the last thing that didn't go through beside the lane, for the status.
func (a *active) trouble(err error, again time.Time) {
	a.mu.Lock()
	a.unlike, a.until = fmt.Errorf("at %s: %w", time.Now().UTC().Format(time.RFC3339), err), again
	a.mu.Unlock()
	a.p.Log(err.Error())
}

// take publishes what the last run left, alone and first, and then opens the first grant of this one.
func (a *active) take(ctx context.Context, end context.CancelCauseFunc, r *publication.Restart, beside *sync.WaitGroup) error {
	f, v, err := r.Claim(ctx)
	if err != nil {
		return err
	}
	a.snapshot = query.New(v)
	lane, err := publication.New(ctx, a.db, f, a.snapshot, map[string]publication.Type{publication.RenewType: {}}, a.shown.Generation, r.Dir, a.auditor)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.lane = lane
	a.mu.Unlock()
	a.lane.Replaced, a.lane.Audited = f.Replaced, a.auditor.Result
	a.lane.Helpless = []error{publication.ErrDamaged, publication.ErrStopped, publication.ErrBehind}
	a.lane.OnStop = func(why error) { // Finish sees by itself what stops before the renewal
		if errors.Is(why, publication.ErrStopped) {
			end(why)
		}
	}
	beside.Go(func() { a.lane.Keep(ctx) })
	return r.Finish(ctx, a.lane)
}

// close ends what open began, the way to the storage last.
func (a *active) close() (err error) {
	if a.copier != nil {
		err = errors.Join(a.copier.Stop(), os.RemoveAll(a.copier.Dir))
	}
	if a.snapshot != nil {
		err = errors.Join(err, a.snapshot.Read((*store.View).Close))
	}
	if a.db != nil {
		err = errors.Join(err, a.db.Close())
	}
	a.via.CloseIdleConnections()
	return err
}

// status is what the owner sees of all this. Nothing in it is taken for granted by anything else.
func (a *active) status() owner.Status {
	a.mu.Lock()
	s, unlike, f, lane := owner.Status{State: a.state, Factory: a.shown.Factory, Generation: a.shown.Generation, Sequence: a.shown.Sequence}, a.unlike, a.frontier, a.lane
	if s.State == owner.Starting {
		s.Why, s.Next = "it takes up what the last run left.", patience
	}
	if lane != nil && !a.until.IsZero() && a.until.Before(time.Now()) { // it went through, or is tried right now
		unlike = nil
	}
	a.mu.Unlock()
	if f != nil {
		s.Sequence = f.Now().Sequence
	}
	if lane != nil {
		if _, failed, pending := lane.Pending(); pending && failed != nil {
			s.Pending, s.Again = strings.ReplaceAll(failed.Error(), "\n", "; "), lane.Next()
			if errors.Is(failed, publication.ErrStops) {
				s.Next = "Repair that, and start PriFly again. If the standby grant is used up by then, only a takeover helps."
			} else if s.Again.IsZero() {
				s.Again = time.Now() // it is being tried
			}
		}
	}
	if unlike != nil {
		s.Holds = strings.Split(unlike.Error(), "\n")
	}
	s.Missing = []string{"this PriFly can't run attempts yet"}
	return s
}
