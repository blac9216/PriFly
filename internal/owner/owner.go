// Package owner is priflyd's door for what only the owner decides: one request and one reply on each
// connection to a Unix socket of its own. The system says who asks, and only the owner's own user may.
package owner

import (
	"context"
	"errors"
	"net"
	"regexp"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Request asks for one operation. cmd/prifly/release.go writes it.
type Request struct {
	Operation  string         `json:"operation"`         // "release.ask", ".confirm", ".show" or ".list", "pilot", or one of question.go's
	Command    string         `json:"command,omitempty"` // of what saves something
	Ask        *admission.Ask `json:"ask,omitempty"`
	Action     string         `json:"action,omitempty"` // what is confirmed
	Digest     string         `json:"digest,omitempty"` // of what was shown
	Typed      string         `json:"typed,omitempty"`
	Initiative string         `json:"initiative,omitempty"` // whose releases are listed, or whose Pilot it is
	Fresh      bool           `json:"fresh,omitempty"`      // a new Pilot, also if one is there
	Question   *Words         `json:"question,omitempty"`
}

// Open is the Disposition of "pilot" once Pilot is there. From then on, the connection is a launcher.Launcher's Talk.
const Open = "OPEN"

// Reply is the answer. With an Error, no outcome is known, and the same command may be asked again.
type Reply struct {
	Error       string              `json:"error,omitempty"`
	Disposition string              `json:"disposition,omitempty"`
	Refused     string              `json:"refused,omitempty"` // why
	Next        string              `json:"next,omitempty"`    // what helps
	Action      string              `json:"action,omitempty"`
	Text        string              `json:"text,omitempty"`
	Digest      string              `json:"digest,omitempty"`
	Phrase      string              `json:"phrase,omitempty"`
	Release     string              `json:"release,omitempty"`
	Releases    []admission.Release `json:"releases,omitzero"` // empty and not left out if there are none
}

var commandID = regexp.MustCompile(`^cmd_[0-9a-f]{32}$`)

// Releases is what a Releaser does.
type Releases interface {
	Ask(context.Context, store.Command, admission.Ask) (admission.Asked, error)
	Confirm(ctx context.Context, c store.Command, action, digest, typed string) (admission.Confirmed, error)
	Show(ctx context.Context, action string) (admission.Asked, error)
}

// Held lets a held upload be tried again, or a command stop waiting for one: a *held.Keeper.
type Held interface {
	Allow(context.Context, store.Command) (publication.Answer, error)
	Cancel(ctx context.Context, command string) (publication.Answer, error)
}

// Server answers the owner.
type Server struct {
	User      uint32 // the owner's, on this system
	Actor     string // and here
	Releases  Releases
	Desk      *attention.Desk
	Held      Held
	Published *query.Snapshot
	Wait      time.Duration // for the caller, and then for the outcome
	Pilot     func(ctx context.Context, initiative string, fresh bool) (net.Conn, error)
	Status    func(context.Context) Status
	Refuse    func() string // is set while the program isn't active, and says why it refuses all but the status
}

// Serve answers each connection until the listener closes.
func (s *Server) Serve(l net.Listener) error {
	return launcher.Serve(l, s.Answer)
}

// Answer answers one connection.
func (s *Server) Answer(conn net.Conn) {
	var pilot net.Conn
	reply, err := s.answer(conn, &pilot)
	if errors.Is(err, publication.ErrConflict) {
		reply = Reply{Refused: "this command ID was used for something else", Next: "use a new one"}
	} else if why, next, is := admission.Refused(err); is {
		reply = Reply{Refused: why, Next: next}
	} else if errors.As(err, new(launcher.Final)) {
		reply = Reply{Refused: err.Error(), Next: "ask for something else"}
	} else if errors.As(err, new(*jsonschema.ValidationError)) || slices.ContainsFunc(refusals, func(one error) bool { return errors.Is(err, one) }) {
		reply = Reply{Refused: err.Error(), Next: "look at the question as it is now"}
	} else if err != nil {
		reply = Reply{Error: err.Error()}
	}
	if err := launcher.Send(conn, s.Wait, reply); pilot != nil && err != nil {
		pilot.Close()
	} else if pilot != nil {
		launcher.Join(conn, pilot)
	}
}

func (s *Server) answer(conn net.Conn, pilot *net.Conn) (out Reply, err error) {
	var r Request
	if _, err := launcher.Receive(conn, s.Wait, &r, s.User); err != nil {
		return out, err
	}
	ctx, stop := context.WithTimeout(context.Background(), s.Wait)
	defer stop()
	c := store.Command{ID: r.Command, Actor: s.Actor, Correlation: r.Command}
	var a publication.Answer
	switch {
	case r.Operation == "status" && s.Status != nil:
		return Reply{Text: s.Status(ctx).String()}, nil
	case r.Operation == "factory.create" || r.Operation == "takeover.show" || r.Operation == "takeover.begin":
		return Reply{Refused: "this PriFly can't do that yet", Next: "a newer one"}, nil
	case s.Refuse != nil:
		return Reply{Refused: s.Refuse(), Next: "\"prifly status\" says what helps"}, nil
	case r.Operation == "release.list":
		return out, s.Published.Read(func(v *store.View) error {
			all, err := admission.Releases(ctx, v, r.Initiative)
			out.Releases = append([]admission.Release{}, all...)
			return err
		})
	case r.Operation == "release.show":
		asked, err := s.Releases.Show(ctx, r.Action)
		return Reply{Action: asked.Action, Text: asked.Text, Digest: asked.Digest, Phrase: asked.Phrase}, err
	case r.Operation == "pilot" && s.Pilot != nil:
		if *pilot, err = s.Pilot(ctx, r.Initiative, r.Fresh); err != nil {
			return Reply{Refused: err.Error(), Next: "ask again once that is over"}, nil
		}
		return Reply{Disposition: Open}, nil
	case !commandID.MatchString(r.Command):
		return out, launcher.Final("no command ID")
	case r.Operation == admission.AskType && r.Ask != nil:
		asked, err := s.Releases.Ask(ctx, c, *r.Ask)
		if err != nil {
			return out, err
		}
		a, out = asked.Answer, Reply{Action: asked.Action, Text: asked.Text, Digest: asked.Digest, Phrase: asked.Phrase}
	case r.Operation == admission.ConfirmType:
		confirmed, err := s.Releases.Confirm(ctx, c, r.Action, r.Digest, r.Typed)
		if err != nil {
			return out, err
		}
		a, out = confirmed.Answer, Reply{Release: confirmed.Release}
	case r.Operation == "command.cancel": // the command is the one that waits
		if a, err = s.Held.Cancel(ctx, r.Command); err != nil {
			return out, err
		}
	default:
		if a, err = s.say(ctx, c, r); err != nil {
			return out, err
		}
	}
	if out.Disposition = string(a.Disposition); a.Rejection != nil {
		out.Refused, out.Next = a.Rejection.Detail, a.Rejection.NextAction
	}
	return out, nil
}
