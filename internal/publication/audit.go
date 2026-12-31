package publication

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/store"
)

// AuditClient is the transport's client that audits.
const AuditClient = "audit"

// When an audit is due (persistence-and-durability.md, "Full-restore audit").
const (
	auditAfter, auditCount, auditIdle = 5 * time.Minute, 20, time.Hour
	auditWait                         = 10 * time.Minute // for one restore: no grant serves longer
)

// Audited is a replica that the auditor restores from.
type Audited interface {
	Restore(ctx context.Context, client string, at uint64, path string) error
}

// Auditor restores the published position in full now and then, beside the lane. It stands before the lane's tickets, to
// hear of each publication.
type Auditor struct {
	Tickets
	Replica   Audited
	Meter     *r2transport.Meter
	Dir       string                                      // its restores
	Published func() (at uint64, image string, err error) // a Frontier's
	Reads     func() int                                  // the most requests of one audit: a Planner's
	Stored    func() (*store.Audit, error)                // the last one that the database has

	mu     sync.Mutex
	at     uint64
	open   []publication // that no audit covers
	last   time.Time     // the last audit that passed
	news   chan struct{} // closed at each change
	result *store.Audit  // not stored yet
}

type publication struct {
	at   uint64
	when time.Time
}

// Begin takes up what was known before a restart: the last audit that was stored, or nil. What is published counts as
// not audited since then.
func (a *Auditor) Begin(last *store.Audit) error {
	at, _, err := a.Published()
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.at, a.last, a.news = at, time.Now(), make(chan struct{})
	if last != nil && last.At.Before(a.last) {
		a.last = last.At
	}
	if last == nil || last.Position < at {
		a.open = []publication{{at, a.last}}
	}
	return nil
}

// change is called with a.mu held.
func (a *Auditor) change() {
	close(a.news)
	a.news = make(chan struct{})
}

func (a *Auditor) due() time.Time {
	idle := a.last.Add(auditIdle)
	if len(a.open) >= auditCount {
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

// passed notes that a restore of the published position at matched.
func (a *Auditor) passed(at uint64, image string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	a.result = &store.Audit{Position: at, Image: image, At: now}
	for len(a.open) > 0 && a.open[0].at <= at {
		a.open = a.open[1:]
	}
	a.last = now
	a.change()
}

// Run audits whenever that is due, until ctx ends.
func (a *Auditor) Run(ctx context.Context) {
	var pause time.Duration
	var next time.Time
	for {
		a.mu.Lock()
		due, news := a.due(), a.news
		a.mu.Unlock()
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
			continue
		}
		pause, next = 0, time.Time{}
	}
}

// Audit is the most requests of one audit: a restore, and if that fails its plan, and each file once more.
func (p *Planner) Audit() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return 2 * (p.files + int(p.Position()-p.at) + 2*p.lists)
}

// Audit restores the published position once. After an error it may be tried again.
func (a *Auditor) Audit(ctx context.Context) error {
	part, err := a.Meter.Reserve(ctx, CompactionClient, r2transport.Room{Requests: a.Reads()})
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
	if err == nil {
		a.passed(at, recorded)
	}
	return err
}
