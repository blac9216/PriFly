// Package artifacts puts the artifacts that a command needs into Factory's storage, under their digests, and proves each
// by reading it back. A command's records may refer to an artifact only with that proof.
package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/storage"
)

const (
	// Largest is the most bytes of one artifact (P12).
	Largest = 128 << 20
	// roundBytes is the most that a first round reserves for its sends, unless one send is larger.
	roundBytes = 128 << 20
	// total is how often an artifact is sent before it is held for the owner. An empty one counts too.
	total = 16
	// askTime is how long a question to a command, or to published state, may take.
	askTime = 2 * time.Second

	firstPause, longestPause = 30 * time.Second, 5 * time.Minute
)

// ErrTotal says that an artifact's rounds sent it as often as they may.
var ErrTotal = errors.New("all its rounds together sent it 16 times")

// ErrNoDecision says that a command was asked whether it is still allowed, and didn't say in time. That refuses nothing.
var ErrNoDecision = errors.New("no answer within 2 s")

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

// Hold is an artifact that is not tried again until the owner decides. Every command that needs it waits.
type Hold struct {
	Digest  string
	Why     error
	Sends   int   // how often this process sent it, in all its rounds
	Damaged bool  // published state names it, and other bytes are in its place
	Unknown error // why published state could not be read: then Damaged is not known
}

// Uploads is the one place that uploads artifacts. What it knows is in memory: after a restart, a pause and a total start
// again, and KeepHeld names the holds that were published.
type Uploads struct {
	Prefix string // before a digest, in every object's key
	Grants Grants

	// All three have to be set, and may be called for several artifacts at once. The last two have to end soon.
	// Named says whether published state names an artifact. The hold and the owner's message wait 2 s for it at most.
	Named func(ctx context.Context, digest string) (bool, error)
	// OnHold tells the owner, once for each hold.
	OnHold func(Hold)
	// OnPause is for the status: why an artifact isn't tried now, and until when. No time means that the owner decides.
	// It may not call Uploads.
	OnPause func(digest string, why error, until time.Time)

	mu  sync.Mutex
	all map[string]*upload
}

// upload is what this process knows of one artifact. Who has the turn may read and change it, but for the last three.
type upload struct {
	turn   chan struct{} // one round at a time
	proof  *Proof
	rounds int
	sent   int       // by all rounds. It stands still while the artifact is held
	again  time.Time // no round before this

	most  int // that sent may reach. These three belong to Uploads.mu
	held  bool
	freed chan time.Time // closed when the owner allows another total
}

func (u *Uploads) of(digest string) *upload {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.all == nil {
		u.all = map[string]*upload{}
	}
	a := u.all[digest]
	if a == nil {
		a = &upload{turn: make(chan struct{}, 1), most: total, freed: make(chan time.Time)}
		u.all[digest] = a
	}
	return a
}

// sender counts what its round sends, and asks the command again before each.
type sender struct {
	Reservation
	check   func(context.Context) error
	sent    int
	stopped error // by the wait for a place, or by the check: this is never the storage's answer
}

func (s *sender) Place(ctx context.Context) (func(), error) {
	leave, err := s.Reservation.Place(ctx)
	if err == nil {
		if err = Ask(ctx, s.check); err == nil { // the wait for a place may have been long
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
	if err == nil && r.Create {
		s.sent++
	}
	return answer, err
}

// Put stores body and returns the proof. It goes on through temporary failures, with a pause after each round, until ctx
// ends. check is asked before every round: is this command still allowed, and current? Its error ends Put, and before
// the first round it means that nothing was sent. While the artifact is held, Put waits for the owner.
// Other commands with the same content wait while check is asked, and it may hold one of the two places that all writes
// share. So Put ends with ErrNoDecision after 2 s without an answer, also if check never returns. It may run on by
// itself then, and must not change anything that others read.
func (u *Uploads) Put(ctx context.Context, mediaType string, body []byte, check func(context.Context) error) (Proof, error) {
	if len(body) > Largest {
		return Proof{}, fmt.Errorf("an artifact has %d bytes, and the most is %d", len(body), Largest)
	}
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

// Ask gives a question 2 seconds, also one that never returns, and fails with ErrNoDecision then. What it says later
// counts for nothing. It runs by itself, so a panic in it is an error: nobody else could catch it.
func Ask(ctx context.Context, question func(context.Context) error) error {
	limited, cancel := context.WithTimeout(ctx, askTime)
	defer cancel()
	said := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				said <- fmt.Errorf("a question panicked: %v", p)
			}
		}()
		said <- question(limited)
	}()
	var err error
	select {
	case err = <-said:
	case <-limited.Done():
	}
	if ctx.Err() != nil {
		return ctx.Err()
	} else if limited.Err() != nil {
		return ErrNoDecision
	}
	return err
}

// try makes one round. If the artifact is to be tried again, it says what to wait for.
func (u *Uploads) try(ctx context.Context, a *upload, digest, mediaType string, body []byte, check func(context.Context) error) (Proof, <-chan time.Time, error) {
	if err := Ask(ctx, check); err != nil {
		return Proof{}, nil, err
	}
	if a.proof != nil {
		return *a.proof, nil, nil
	}
	u.mu.Lock()
	most, held, freed := a.most, a.held, a.freed
	u.mu.Unlock()
	if held {
		return Proof{}, freed, nil
	}
	if wait := time.Until(a.again); wait > 0 {
		return Proof{}, time.After(wait), nil // another command's round ran out
	}
	size, sends := int64(len(body)), 1
	if a.rounds == 0 {
		sends = int(max(1, min(storage.Sends, roundBytes/max(size, 1))))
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
	a.sent += s.sent
	pause := min(firstPause<<min(a.rounds-1, 10), longestPause)
	switch {
	case err == nil:
		a.proof = &Proof{Digest: digest, Location: "r2:" + key, Size: size}
		return *a.proof, nil, nil
	case s.stopped != nil:
		err = s.stopped
	case errors.Is(err, storage.ErrFinal) || errors.Is(err, storage.ErrOtherBytes):
		u.hold(ctx, a, digest, err)
		return Proof{}, freed, nil
	case a.sent >= most: // also when the command ended with the last send
		u.hold(ctx, a, digest, fmt.Errorf("%w: %w", ErrTotal, err))
		return Proof{}, freed, nil
	case ctx.Err() == nil && (errors.Is(err, storage.ErrRanOut) || errors.Is(err, storage.ErrRefused)):
		a.again = time.Now().Add(pause)
		u.OnPause(digest, err, a.again)
		return Proof{}, time.After(pause), nil
	}
	// The command ends here, or its place never came. Neither says anything of the sends before.
	if s.sent == 0 { // another command still has this round
		a.rounds--
	} else { // the others wait too
		a.again = time.Now().Add(pause)
		u.OnPause(digest, fmt.Errorf("the command that sent it has ended: %w", err), a.again)
	}
	return Proof{}, nil, err
}

// hold holds an artifact, and tells the owner.
func (u *Uploads) hold(ctx context.Context, a *upload, digest string, why error) {
	h := Hold{Digest: digest, Why: why, Sends: a.sent}
	if errors.Is(why, storage.ErrOtherBytes) {
		named := make(chan bool, 1)
		h.Unknown = Ask(ctx, func(ctx context.Context) error {
			is, err := u.Named(ctx, digest)
			named <- is
			return err
		})
		h.Damaged = h.Unknown == nil && <-named
	}
	u.keep(digest, why)
	u.OnHold(h)
}

// KeepHeld holds an artifact whose hold was published before a restart. It has to be called before any upload starts.
func (u *Uploads) KeepHeld(digest string) {
	u.keep(digest, errors.New("it was stopped before PriFly started, and the owner has a question about it"))
}

func (u *Uploads) keep(digest string, why error) {
	a := u.of(digest)
	u.mu.Lock()
	defer u.mu.Unlock() // the owner's answer comes after this, or the status would show it as held for good
	a.held = true
	u.OnPause(digest, why, time.Time{})
}

// Allow is the owner's decision to try a held artifact again, with another total. Every command that waits goes on.
func (u *Uploads) Allow(digest string) error {
	a := u.of(digest)
	u.mu.Lock()
	defer u.mu.Unlock()
	if !a.held {
		return fmt.Errorf("artifact %s is not held", digest)
	}
	a.held, a.most = false, a.sent+total
	u.OnPause(digest, errors.New("the owner has allowed it"), time.Now())
	close(a.freed)
	a.freed = make(chan time.Time)
	return nil
}
