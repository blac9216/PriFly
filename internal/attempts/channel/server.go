package channel

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
)

// Keeper is what the server needs of package saved.
type Keeper interface {
	// Load returns the attempt's published binding, if it has one.
	Load(ctx context.Context, attempt string) (attempts.Binding, bool, error)
	// Arrived notes when a result came, so that it isn't late because nobody can judge it yet.
	Arrived(ctx context.Context, attempt string, presented, raw []byte) error
	// Accept answers a result. An error means that it is neither accepted nor refused.
	Accept(ctx context.Context, attempt string, presented, raw []byte, running bool) (attempts.Reply, attempts.Reason, error)
	// Ended says whether the attempt has a published result.
	Ended(ctx context.Context, attempt string) (bool, error)
}

// Server answers one attempt's messages. A result goes to Keeper. The other kinds are kept in
// memory only, so a restart forgets them. Nothing limits how many an attempt sends yet: #74 does.
type Server struct {
	Attempt    string
	Generation int64
	Keeper     Keeper
	Now        func() time.Time
	// Running says whether the attempt runs, and whether that is known. It is asked only about
	// an authenticated message.
	Running func(context.Context) (running, known bool)
	// Deliver is given each accepted message that is not a result. It is provisional.
	Deliver func(attempts.Message)
	// Rejected, if set, is told the controller's own reason for a rejection. Messages that come at
	// once are answered at once, so it can be called again before it returns.
	Rejected func(attempts.Reason)

	mu       sync.Mutex // held while a message that is not a result is judged
	progress int64
	earlier  []attempts.Answer
	ended    bool
}

// Answer answers one request, or says that it can't.
func (s *Server) Answer(ctx context.Context, q Request) (Response, bool) {
	b, found, err := s.Keeper.Load(ctx, s.Attempt)
	if err != nil {
		return Response{}, false // nobody can be authenticated now
	}
	if !found {
		return s.rejected(attempts.Refused, "binding"), true
	}
	// These reasons don't depend on the state, so nobody is asked whether the attempt runs.
	first := attempts.Decide(b, q.Secret, q.Message, attempts.State{Generation: s.Generation})
	switch first.Receipt.Reason {
	case attempts.Refused, attempts.TooLarge, attempts.Malformed:
		return s.rejected(first.Receipt.Reason, first.Why), true
	}
	var m attempts.Message
	_ = json.Unmarshal(q.Message, &m) // Decide has read it, so it can be read
	if m.Kind == attempts.Result && s.Keeper.Arrived(ctx, s.Attempt, q.Secret, q.Message) != nil {
		return Response{NotKnown: true}, true
	}
	running, known := s.Running(ctx)
	if !known {
		return Response{NotKnown: true}, true
	}
	s.mu.Lock()
	d := attempts.Decide(b, q.Secret, q.Message, attempts.State{Now: s.Now(), Generation: s.Generation, Running: running, Progress: s.progress, Earlier: s.earlier})
	if m.Kind == attempts.Result && d.Receipt.Reason != attempts.Conflict {
		s.mu.Unlock()
		return s.result(ctx, q, running), true
	}
	defer s.mu.Unlock()
	if d.Message != nil {
		if ended, err := s.over(ctx); err != nil {
			return Response{NotKnown: true}, true
		} else if ended {
			return provisional(s.rejected(attempts.Ended, attempts.Ended)), true
		}
		if m.Kind == attempts.Progress {
			s.progress = m.Number
		}
		s.earlier = append(s.earlier, attempts.Answer{CommandID: m.CommandID, Kind: m.Kind, Digest: d.Digest, Receipt: d.Receipt})
		s.Deliver(m)
	} else if d.Receipt.Outcome == attempts.Rejected {
		r := s.rejected(d.Receipt.Reason, d.Why)
		r.Provisional = m.Kind != attempts.Result
		return r, true
	}
	return provisional(Response{Reply: &attempts.Reply{Receipt: d.Receipt}}), true
}

func provisional(r Response) Response { r.Provisional = true; return r }

func (s *Server) rejected(told, why attempts.Reason) Response {
	if s.Rejected != nil {
		s.Rejected(why)
	}
	return Response{Reply: &attempts.Reply{Receipt: attempts.Receipt{Outcome: attempts.Rejected, Reason: told}}}
}

// result passes a result on. If the keeper can't say what became of it, neither can this.
func (s *Server) result(ctx context.Context, q Request, running bool) Response {
	r, why, err := s.Keeper.Accept(ctx, s.Attempt, q.Secret, q.Message, running)
	if err != nil {
		return Response{NotKnown: true}
	}
	if r.Outcome != attempts.Rejected {
		s.mu.Lock()
		s.ended = true
		s.mu.Unlock()
	} else if s.Rejected != nil {
		s.Rejected(why)
	}
	return Response{Reply: &r}
}

// over reports whether a result was accepted. After a restart it learns that from a published
// one only: until then a provisional message may still come through, and it ends nothing.
func (s *Server) over(ctx context.Context) (ended bool, err error) {
	if !s.ended {
		s.ended, err = s.Keeper.Ended(ctx, s.Attempt)
	}
	return s.ended, err
}
