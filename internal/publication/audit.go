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

// auditWait is for one restore: no grant serves longer.
const auditWait = 10 * time.Minute

// Audited is a replica that the auditor restores from.
type Audited interface {
	Restore(ctx context.Context, client string, at uint64, path string) error
}

// Auditor restores the published position in full, beside the lane.
type Auditor struct {
	Replica   Audited
	Meter     *r2transport.Meter
	Dir       string                                      // its restores
	Published func() (at uint64, image string, err error) // a Frontier's
	Reads     func() int                                  // the most requests of one audit: a Planner's

	mu     sync.Mutex
	result *store.Audit // not published yet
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
	a.result = &store.Audit{Position: at, Image: image, At: time.Now()}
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
