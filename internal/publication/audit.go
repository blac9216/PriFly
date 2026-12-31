package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// AuditClient is the transport's client that audits.
const AuditClient = "audit"

// When an audit is due, and when saving is held for one that is late (persistence-and-durability.md, "Full-restore audit").
const (
	auditAfter, auditCount, auditIdle = 5 * time.Minute, 20, time.Hour
	lateAfter, lateIdle               = 15 * time.Minute, 75 * time.Minute
	auditWait                         = 10 * time.Minute // for one restore: no grant serves longer
)

// ErrOverdue says that saving waits for an audit.
var ErrOverdue = errors.New("a full check of what is stored is overdue, and nothing more is saved until one passes")

// Audited is a replica that the auditor restores from.
type Audited interface {
	Restore(ctx context.Context, client string, at uint64, path string) error
	Files(ctx context.Context, client string, at uint64) ([]replica.Part, error)
}

// Auditor restores the published position in full now and then, beside the lane. It stands before the lane's tickets, and
// gives none while an audit is late, or after one found damage.
type Auditor struct {
	Tickets
	Replica   Audited
	Transport *r2transport.Transport
	Meter     *r2transport.Meter
	Lineage   string
	Dir       string                                      // its restores, and the mark of a mismatch
	Published func() (at uint64, image string, err error) // a Frontier's
	Reads     func() int                                  // the most requests of one audit: a Planner's
	Stored    func() (*store.Audit, error)                // the last one that the database has

	mu       sync.Mutex
	at       uint64
	open     []publication // that no audit covers
	last     time.Time     // the last audit that passed
	failed   error         // the last try's error
	doubt    bool          // a restore failed, and no audit since says why
	mismatch error
	wants    bool          // room, which a renewal may bring
	news     chan struct{} // closed at each change
	result   *store.Audit  // not stored yet
}

type publication struct {
	at   uint64
	when time.Time
}

// Begin takes up what was known before a restart: the last audit that was stored, or nil. What is published counts as
// not audited since then.
func (a *Auditor) Begin(last *store.Audit) error {
	at, image, err := a.Published()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(a.mark())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.at, a.last, a.news = at, time.Now(), make(chan struct{})
	if last != nil && last.At.Before(a.last) {
		a.last = last.At
	}
	if last == nil || last.Position != at || last.Image != image {
		a.open = []publication{{at, a.last}}
	}
	if err == nil {
		a.mismatch = fmt.Errorf("%w: %s", replica.ErrMismatch, b)
	}
	return nil
}

func (a *Auditor) mark() string { return filepath.Join(a.Dir, "mismatch") }

// change is called with a.mu held.
func (a *Auditor) change() {
	close(a.news)
	a.news = make(chan struct{})
}

// late is when saving is held.
func (a *Auditor) late() time.Time {
	t := a.last.Add(lateIdle)
	if len(a.open) > 0 && a.open[0].when.Add(lateAfter).Before(t) {
		t = a.open[0].when.Add(lateAfter)
	}
	return t
}

func (a *Auditor) due() time.Time {
	idle := a.last.Add(auditIdle)
	if a.doubt || len(a.open) >= auditCount {
		return time.Time{}
	} else if len(a.open) > 0 && a.open[0].when.Add(auditAfter).Before(idle) {
		return a.open[0].when.Add(auditAfter)
	}
	return idle // what is published while an idle audit waits or fails doesn't put it off
}

// Admit implements Admitter: the auditor passes on what the tickets behind it know of the storage limit.
func (a *Auditor) Admit(ctx context.Context, published *store.View) error {
	if t, knows := a.Tickets.(Admitter); knows {
		return t.Admit(ctx, published)
	}
	return nil
}

func (a *Auditor) hold() error {
	if a.mismatch != nil {
		return a.mismatch
	} else if !time.Now().Before(a.late()) {
		return errors.Join(ErrOverdue, a.failed)
	}
	return nil
}

// Hold is why nothing is saved, or nil. It is provisional: no record of it can be published while it stands.
func (a *Auditor) Hold() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hold()
}

// Allow is Grants': a renewal is published during a hold only if a late audit has no room.
func (a *Auditor) Allow() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mismatch == nil && a.wants {
		return nil
	}
	return a.hold()
}

// Take implements Tickets: no group begins or grows during a hold.
func (a *Auditor) Take(ctx context.Context, v *store.View, writes store.Size, had *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
	a.mu.Lock()
	hold, news := a.hold(), a.news
	a.mu.Unlock()
	if hold != nil {
		return nil, news, nil
	}
	return a.Tickets.Take(ctx, v, writes, had)
}

// Give implements Tickets. It is called after each publication.
func (a *Auditor) Give(t *r2transport.Ticket) {
	a.Tickets.Give(t)
	at, _, err := a.Published()
	last, e := a.Stored()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil || at == a.at {
		return
	}
	a.at, a.open = at, append(a.open, publication{at, time.Now()})
	if a.result != nil && e == nil && last != nil && last.At.Equal(a.result.At) {
		a.result = nil
	}
	a.change()
}

// Result is the last audit that passed, for the next commit to store, or nil if it is stored.
func (a *Auditor) Result() *store.Audit {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.result
}

// Restored says how a restore of a published position ended, whoever ran it: it matched, or it is a mismatch. After
// another error an audit is due, which finds out whether the files are at fault.
func (a *Auditor) Restored(at uint64, image string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if errors.Is(err, replica.ErrMismatch) {
		if a.mismatch == nil {
			a.mismatch = errors.Join(err, a.keep(err))
			a.change()
		}
		return
	} else if a.mismatch != nil || err != nil {
		if a.mismatch == nil {
			a.failed = err // also if no grant is open, and so no audit can say more
			if !a.doubt {
				a.doubt = true
				a.change()
			}
		}
		return
	}
	now := time.Now()
	a.result = &store.Audit{Position: at, Image: image, At: now}
	if late := a.late(); !now.Before(late) {
		a.result.Held = late
	}
	for len(a.open) > 0 && a.open[0].at <= at {
		a.open = a.open[1:]
	}
	a.last, a.failed, a.doubt = now, nil, false
	a.change()
}

// keep leaves the mark that holds saving after a restart too. Only an explicit recovery takes it away.
func (a *Auditor) keep(err error) error {
	f, e := os.OpenFile(a.mark(), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if e != nil {
		return e
	}
	_, e = f.WriteString(err.Error())
	e = errors.Join(e, f.Sync(), f.Close())
	d, err := os.Open(a.Dir)
	if err != nil {
		return errors.Join(e, err)
	}
	return errors.Join(e, d.Sync(), d.Close())
}

// Run audits whenever that is due, until ctx ends or a mismatch is found.
func (a *Auditor) Run(ctx context.Context) {
	var pause time.Duration
	var next time.Time
	for {
		a.mu.Lock()
		due, stop, news := a.due(), a.mismatch != nil, a.news
		a.mu.Unlock()
		if stop {
			return
		}
		if next.After(due) {
			due = next
		}
		if wait := time.Until(due); wait > 0 {
			select {
			case <-news:
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
			continue
		}
		if err := a.Audit(ctx); ctx.Err() != nil {
			return
		} else if err != nil {
			pause = min(max(2*pause, 30*time.Second), 5*time.Minute)
			next = time.Now().Add(pause)
			a.mu.Lock()
			a.failed = err
			a.mu.Unlock()
			continue
		}
		pause, next = 0, time.Time{}
	}
}

// Audit is the most requests of one audit: a restore, and if that fails its plan, and each file once more.
func (p *Planner) Audit() int {
	return 2 * p.Whole().Requests
}

// Audit restores the published position once. After an error that is no mismatch it may be tried again.
func (a *Auditor) Audit(ctx context.Context) error {
	want := func(w bool) {
		a.mu.Lock()
		a.wants = w
		a.mu.Unlock()
	}
	want(true)
	part, err := a.Meter.Reserve(ctx, CompactionClient, r2transport.Room{Requests: a.Reads()})
	want(false)
	if err != nil {
		return err
	}
	defer func() {
		a.Meter.Use(AuditClient, nil)
		part.Release()
		a.Meter.Wake()
	}()
	at, recorded, err := a.Published()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, auditWait)
	defer cancel()
	a.Meter.Use(AuditClient, part)
	im := &replica.Image{Path: filepath.Join(a.Dir, "audit.db")}
	defer im.Discard()
	err = im.Seed(ctx, func(ctx context.Context, at uint64, path string) error {
		return a.Replica.Restore(ctx, AuditClient, at, path)
	}, at, recorded)
	if err != nil && !errors.Is(err, replica.ErrMismatch) {
		// The program doesn't say why it failed, so what it would read is read here.
		err = errors.Join(err, a.reread(ctx, at))
	}
	a.Restored(at, recorded, err)
	return err
}

func (a *Auditor) reread(ctx context.Context, at uint64) error {
	files, err := a.Replica.Files(ctx, AuditClient, at)
	if err != nil {
		return err
	}
	return replica.Check(ctx, a.Transport.For(AuditClient), a.Lineage, files)
}

// Reread is for a restart whose restore failed, while no grant has room for an audit. It reads the files of the published
// position, and charges part. If they are at fault, that is replica.ErrMismatch. Files that are sound don't count as an
// audit.
func (a *Auditor) Reread(ctx context.Context, part *r2transport.Account) error {
	at, _, err := a.Published()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, auditWait)
	defer cancel()
	a.Meter.Use(AuditClient, part)
	defer a.Meter.Use(AuditClient, nil)
	return a.reread(ctx, at)
}

// Guard keeps the coordination record's update from being sent once a mismatch is known. What was sent before can still
// be read.
func (a *Auditor) Guard(t storage.Transport) storage.Transport { return guarded{t, a} }

type guarded struct {
	storage.Transport
	a *Auditor
}

func (g guarded) Send(ctx context.Context, r storage.Request) (storage.Answer, error) {
	g.a.mu.Lock()
	err := g.a.mismatch
	g.a.mu.Unlock()
	if err != nil && (r.Create || r.On != "") {
		return storage.Answer{}, err
	}
	return g.Transport.Send(ctx, r)
}
