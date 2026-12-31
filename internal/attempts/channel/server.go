package channel

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
)

// Keeper is what the server needs of package saved.
type Keeper interface {
	// Load returns the attempt's published binding, if it has one.
	Load(ctx context.Context, attempt string) (attempts.Binding, bool, error)
	// Arrived notes when a result came, so that it isn't late because nobody can judge it yet.
	Arrived(ctx context.Context, attempt string, presented, raw []byte) error
	// Accept answers a result, or a report that is saved: a blocker, or progress with a size statement. progress is the latest number. An error means that it is neither accepted nor refused.
	Accept(ctx context.Context, attempt string, presented, raw []byte, running bool, progress int64) (attempts.Reply, attempts.Reason, error)
	// Status says what a saved message's answer is now, and whether it is known.
	Status(ctx context.Context, attempt, command string) (attempts.Reply, bool, error)
	// Taken returns the command ID of the attempt's saved result, published or not, or "".
	Taken(ctx context.Context, attempt string) (command string, err error)
	// Received says that an authenticated message came. Until answered is called, the attempt can't end.
	Received(attempt string) (answered func())
}

// most is how many messages are remembered before one of kind k is refused. A stuck Worker has 100 more.
func most(k attempts.Kind) int {
	if k == attempts.Progress || k == attempts.ContextRequest {
		return 1000
	}
	return 1100
}

// Server answers one attempt's messages. A result and the reports that are saved go to Keeper. The other kinds are kept in
// memory only, so a restart forgets them.
type Server struct {
	Attempt    string
	Generation int64
	Keeper     Keeper
	Now        func() time.Time
	// Running says whether the attempt runs, and whether that is known. It is asked only about
	// an authenticated message.
	Running func(context.Context) (running, known bool)
	// Deliver is given each accepted message of which nothing is saved. It is provisional.
	Deliver func(attempts.Message)
	// Rejected, if set, is told the controller's own reason for a rejection. Messages that come at
	// once are answered at once, so it can be called again before it returns.
	Rejected func(attempts.Reason)

	mu       sync.Mutex // held while a message that is not a result is judged
	progress int64
	earlier  []attempts.Answer
	waiting  int // saved messages that the keeper has not answered yet, so that nobody knows if they are saved
}

// Answer answers one request, or says that it can't.
func (s *Server) Answer(ctx context.Context, q Request) (Response, bool) {
	b, found, err := s.Keeper.Load(ctx, s.Attempt)
	if err != nil {
		return Response{}, false // nobody can be authenticated now
	} else if !found {
		return s.rejected(attempts.Refused, "binding"), true
	}
	if q.Status != "" {
		if !b.Proves(q.Secret, s.Generation) {
			return s.rejected(attempts.Refused, "secret"), true
		}
		return s.status(ctx, q.Status), true
	}
	// These reasons don't depend on the state, so nobody is asked whether the attempt runs.
	first := attempts.Decide(b, q.Secret, q.Message, attempts.State{Generation: s.Generation})
	if r := first.Receipt.Reason; r == attempts.Refused || r == attempts.TooLarge || r == attempts.Malformed {
		return s.rejected(r, first.Why), true
	}
	defer s.Keeper.Received(s.Attempt)() // any answer ends the wait: after "not known", perhaps nobody sends it again
	var m attempts.Message
	_ = json.Unmarshal(q.Message, &m) // Decide has read it, so it can be read
	if m.Kind == attempts.Result && s.Keeper.Arrived(ctx, s.Attempt, q.Secret, q.Message) != nil {
		return Response{NotKnown: true}, true
	}
	report, what, err := results.ParseSaved(m)
	if err != nil {
		return s.rejected(attempts.Malformed, what), true
	}
	kept := m.Kind == attempts.Result || report != nil
	running, known := s.Running(ctx)
	if !known {
		return Response{NotKnown: true}, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	earlier := s.earlier
	if !kept {
		if _, saved, err := s.Keeper.Status(ctx, s.Attempt, m.CommandID); err != nil {
			return Response{NotKnown: true}, true
		} else if saved { // with other bytes, because these hold nothing that is saved
			earlier = append(earlier, attempts.Answer{CommandID: m.CommandID})
		}
		if saved, err := s.Keeper.Taken(ctx, s.Attempt); err != nil {
			return Response{NotKnown: true}, true
		} else if saved != "" {
			earlier = append(earlier, attempts.Answer{CommandID: saved, Kind: attempts.Result})
		}
	}
	d := attempts.Decide(b, q.Secret, q.Message, attempts.State{Now: s.Now(), Generation: s.Generation, Running: running, Progress: s.progress, Earlier: earlier})
	if report != nil && s.waiting > 0 {
		return Response{NotKnown: true}, true
	} else if kept && d.Receipt.Reason != attempts.Conflict {
		return s.saved(ctx, q, m.Number, running), true
	}
	if d.Message != nil && s.waiting > 0 {
		return Response{NotKnown: true}, true
	} else if d.Message != nil && len(s.earlier) >= most(m.Kind) {
		d.Receipt = attempts.Receipt{Outcome: attempts.Rejected, Reason: attempts.TooMany}
		s.rejected(attempts.TooMany, attempts.TooMany)
	} else if d.Message != nil {
		s.progress = max(s.progress, m.Number) // the other kinds have none
		s.earlier = append(s.earlier, attempts.Answer{CommandID: m.CommandID, Kind: m.Kind, Digest: d.Digest, Receipt: d.Receipt})
		s.Deliver(m)
	} else if d.Receipt.Outcome == attempts.Rejected {
		s.rejected(d.Receipt.Reason, d.Why)
	}
	return Response{Reply: &attempts.Reply{Receipt: d.Receipt, Provisional: !kept}}, true
}

// status answers a question about an earlier message.
func (s *Server) status(ctx context.Context, command string) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.earlier {
		if a.CommandID == command {
			return Response{Reply: &attempts.Reply{Receipt: a.Receipt, Provisional: true}}
		}
	}
	if r, known, err := s.Keeper.Status(ctx, s.Attempt, command); err == nil && known {
		return Response{Reply: &r}
	}
	return Response{NotKnown: true}
}

func (s *Server) rejected(told, why attempts.Reason) Response {
	if s.Rejected != nil {
		s.Rejected(why)
	}
	return Response{Reply: &attempts.Reply{Receipt: attempts.Receipt{Outcome: attempts.Rejected, Reason: told}}}
}

// saved passes on a message that is saved, and lets other messages be judged meanwhile. If the keeper can't say
// what became of it, neither can this. Its caller holds s.mu.
func (s *Server) saved(ctx context.Context, q Request, number int64, running bool) Response {
	s.waiting++
	progress := s.progress
	s.mu.Unlock()
	r, why, err := s.Keeper.Accept(ctx, s.Attempt, q.Secret, q.Message, running, progress)
	s.mu.Lock()
	s.waiting--
	if err != nil {
		return Response{NotKnown: true}
	}
	if r.Outcome == attempts.Rejected {
		s.rejected(r.Reason, why)
	} else {
		s.progress = max(s.progress, number) // a result has none
	}
	return Response{Reply: &r}
}
