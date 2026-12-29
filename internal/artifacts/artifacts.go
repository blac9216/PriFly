// Package artifacts puts the artifacts that a command needs into Factory's storage, under their digests, and proves each
// by reading it back. A command's records may refer to an artifact only with that proof.
package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/storage"
)

const firstPause, longestPause = 30 * time.Second, 5 * time.Minute

// Proof says that an artifact was read back from Factory's storage, byte for byte. Its fields are store.Artifact's.
type Proof struct {
	Digest, Location string
	Size             int64
}

// Grants reserves room before anything is sent. A Reservation's transport refuses what doesn't fit in it.
type Grants interface {
	// Reserve waits until there is room for so many bytes, writes and reads, or fails.
	Reserve(ctx context.Context, bytes int64, writes, reads int) (Reservation, error)
}

// Reservation sends and charges. Release gives back what was not used.
type Reservation interface {
	storage.Transport
	Release()
}

// Uploads is the one place that uploads artifacts. What it knows is in memory: after a restart, a pause is forgotten.
type Uploads struct {
	Prefix  string // before a digest, in every object's key
	Grants  Grants
	OnPause func(digest string, why error, until time.Time) // for the status

	mu  sync.Mutex
	all map[string]*upload
}

// upload is what this process knows of one artifact. Who has the turn may read and change it.
type upload struct {
	turn   chan struct{} // one round at a time
	proof  *Proof
	rounds int
	again  time.Time // no round before this
}

func (u *Uploads) of(digest string) *upload {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.all == nil {
		u.all = map[string]*upload{}
	}
	a := u.all[digest]
	if a == nil {
		a = &upload{turn: make(chan struct{}, 1)}
		u.all[digest] = a
	}
	return a
}

// Put stores body and returns the proof. It goes on through temporary failures, with a pause after each round, until ctx
// ends. check is asked before every round: is this command still allowed, and current? Its error ends Put, and before
// the first round it means that nothing was sent. A final answer, or other bytes in its place, ends Put too.
func (u *Uploads) Put(ctx context.Context, mediaType string, body []byte, check func(context.Context) error) (Proof, error) {
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	a := u.of(digest)
	for {
		select {
		case a.turn <- struct{}{}:
		case <-ctx.Done():
			return Proof{}, ctx.Err()
		}
		proof, wait, err := u.try(ctx, a, digest, mediaType, body, check)
		<-a.turn
		if wait == nil {
			return proof, err
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return Proof{}, ctx.Err()
		}
	}
}

// try makes one round. If the artifact is to be tried again, it says what to wait for.
func (u *Uploads) try(ctx context.Context, a *upload, digest, mediaType string, body []byte, check func(context.Context) error) (Proof, <-chan time.Time, error) {
	if err := check(ctx); err != nil {
		return Proof{}, nil, err
	}
	if a.proof != nil {
		return *a.proof, nil, nil
	}
	if wait := time.Until(a.again); wait > 0 {
		return Proof{}, time.After(wait), nil // another command's round ran out
	}
	size, sends := int64(len(body)), 1
	if a.rounds == 0 {
		sends = storage.Sends
	}
	r, err := u.Grants.Reserve(ctx, int64(sends)*size, sends, storage.Sends)
	if err != nil {
		return Proof{}, nil, err
	}
	defer r.Release()
	if err := check(ctx); err != nil { // the wait for room may have been long
		return Proof{}, nil, err
	}
	a.rounds++
	key := u.Prefix + digest
	err = storage.Create(ctx, r, key, mediaType, body, sends)
	pause := min(firstPause<<min(a.rounds-1, 10), longestPause)
	switch {
	case err == nil:
		a.proof = &Proof{Digest: digest, Location: "r2:" + key, Size: size}
		return *a.proof, nil, nil
	case errors.Is(err, storage.ErrRanOut) || errors.Is(err, storage.ErrRefused):
		a.again = time.Now().Add(pause)
		u.OnPause(digest, err, a.again)
		return Proof{}, time.After(pause), nil
	}
	return Proof{}, nil, err
}
