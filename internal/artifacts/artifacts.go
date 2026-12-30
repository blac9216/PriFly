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
	Prefix string // before a digest, in every object's key
	Grants Grants
	// OnPause is for the status. It has to be set, and may be called for several artifacts at once.
	OnPause func(digest string, why error, until time.Time)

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

// sender notes whether its round sent anything, and asks the command again before each.
type sender struct {
	Reservation
	check   func(context.Context) error
	sent    bool
	stopped error // by the wait for a place, or by the check: this is never the storage's answer
}

func (s *sender) Place(ctx context.Context) (func(), error) {
	leave, err := s.Reservation.Place(ctx)
	if err == nil {
		if err = s.check(ctx); err == nil { // the wait for a place may have been long
			return leave, nil
		}
		leave()
	}
	if ctx.Err() == nil { // else the round's time is over, and nobody refused
		s.stopped = err
	}
	return nil, err
}

func (s *sender) Send(ctx context.Context, r storage.Request) (storage.Answer, error) {
	answer, err := s.Reservation.Send(ctx, r)
	if err == nil {
		s.sent = true
	}
	return answer, err
}

// Put stores body and returns the proof. It goes on through temporary failures, with a pause after each round, until ctx
// ends. check is asked before every round: is this command still allowed, and current? Its error ends Put, and before
// the first round it means that nothing was sent. A final answer, or other bytes in its place, ends Put too.
// Other commands with the same content wait while check is asked, so it has to end soon.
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
	a.rounds++
	s := &sender{Reservation: r, check: check}
	key := u.Prefix + digest
	err = storage.Create(ctx, s, key, mediaType, body, sends)
	pause := min(firstPause<<min(a.rounds-1, 10), longestPause)
	switch {
	case err == nil:
		a.proof = &Proof{Digest: digest, Location: "r2:" + key, Size: size}
		return *a.proof, nil, nil
	case s.stopped != nil:
		err = s.stopped
	case ctx.Err() == nil && (errors.Is(err, storage.ErrRanOut) || errors.Is(err, storage.ErrRefused)):
		a.again = time.Now().Add(pause)
		u.OnPause(digest, err, a.again)
		return Proof{}, time.After(pause), nil
	}
	// The answer is final, the command ends here, or its place never came. The last two say nothing of the sends before.
	if !s.sent { // another command still has this round
		a.rounds--
	} else {
		a.again = time.Now().Add(pause)
	}
	return Proof{}, nil, err
}
