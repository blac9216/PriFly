package artifacts

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sync"
	"time"
)

// Waits says which commands' uploads don't go on now, and why.
type Waits struct {
	uploads *Uploads
	mu      sync.Mutex
	all     map[*Wait]bool  // every upload that was asked for
	last    map[string]Wait // why each artifact waited last, and until when, also while no command wants it
}

// Wait is a command whose upload doesn't go on now, for the status.
type Wait struct {
	Command, Digest string
	Why             string
	Until           time.Time // when it is tried again, or zero if only the owner can decide that
}

// Watch returns the Waits of u, whose OnPause tells it. It has to be called before KeepHeld.
func Watch(u *Uploads) *Waits {
	w := &Waits{uploads: u, all: map[*Wait]bool{}, last: map[string]Wait{}}
	u.OnPause = func(digest string, why error, until time.Time) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.last[digest] = Wait{Why: why.Error(), Until: until}
	}
	return w
}

// Of has a command's uploads, which the status shows while they wait.
type Of struct {
	*Waits
	Command string
}

// Put is Uploads.Put.
func (o Of) Put(ctx context.Context, mediaType string, body []byte, check func(context.Context) error) (Proof, error) {
	sum := sha256.Sum256(body)
	one := &Wait{Command: o.Command, Digest: hex.EncodeToString(sum[:])}
	o.mu.Lock()
	o.all[one] = true
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		delete(o.all, one)
	}()
	return o.uploads.Put(ctx, mediaType, body, check)
}

// Waiting are the commands whose uploads don't go on now, by their IDs.
func (w *Waits) Waiting() (out []Wait) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for one := range w.all {
		if l := w.last[one.Digest]; l.Why != "" && (l.Until.IsZero() || l.Until.After(time.Now())) {
			out = append(out, Wait{one.Command, one.Digest, l.Why, l.Until})
		}
	}
	slices.SortFunc(out, func(a, b Wait) int { return cmp.Or(cmp.Compare(a.Command, b.Command), cmp.Compare(a.Digest, b.Digest)) })
	return out
}
