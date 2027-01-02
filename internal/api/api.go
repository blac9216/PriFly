// Package api is priflyd's local door for the prifly command: one request and one reply on each
// connection to a Unix socket. The system says who asks, so a request carries no credential. It releases
// and approves nothing: what the owner decides has another door.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// Request asks for one operation. The prifly command writes it.
type Request struct {
	Operation string            `json:"operation"` // "bundle.import", "query", or one of spoken
	Command   string            `json:"command"`
	Files     map[string][]byte `json:"files"` // bundle.json, and each file that it names, by path
	Query     *query.Ask        `json:"query,omitempty"`
	Question  *attention.Words  `json:"question,omitempty"`
}

// Reply is the answer. With an Error, no outcome is known, and the same command may be asked again. With Findings and
// no Disposition, the door itself refused: it did nothing, and asking the same again never helps.
type Reply struct {
	Error       string   `json:"error,omitempty"`
	Disposition string   `json:"disposition,omitempty"`
	Sequence    int64    `json:"published_sequence"`
	Generation  int64    `json:"generation"`
	Package     string   `json:"package,omitempty"`
	Producer    string   `json:"producer,omitempty"`
	Unknown     string   `json:"unknown_producer,omitempty"`
	Unsaved     []string `json:"unsaved,omitempty"`
	Findings    []string `json:"findings,omitempty"`
	Notices     []string `json:"notices,omitempty"`

	Refused string        `json:"refused,omitempty"` // why a query has no answer, or a question wasn't changed, which asking again won't change
	Answer  *query.Answer `json:"answer,omitempty"`
}

const (
	maxFiles   = 10_000
	maxRequest = 12 << 20 // bytes: what an import saves at most, as the request writes it
	// maxWords is in bytes of one command's words, as an answer writes them. The prifly command reads 16 MiB, which has to hold
	// a question, in which each part may come from another command, and 51 rows with the words of up to three commands each.
	maxWords = 64 << 10
)

var commandID = regexp.MustCompile(`^cmd_[0-9a-f]{32}$`)

// badPath are the errors of admission.Unpack that a file's path causes, and not the disk.
var badPath = []error{syscall.EINVAL, syscall.ENOTDIR, syscall.EISDIR, syscall.EEXIST, syscall.ENAMETOOLONG}

// spoken is all that can be done with a question here. It changes words, or ends an observation, and decides nothing.
var spoken = []string{"attention.observe", "attention.end", "attention.reword", "attention.not_clear"}

// Server answers requests.
type Server struct {
	Actors map[uint32]string                                                      // the actor that each user of the system may ask as
	Import func(context.Context, store.Command, string) (admission.Answer, error) // an Importer's
	Query  func(context.Context, query.Ask) (query.Answer, error)                 // a Reader's
	Desk   *attention.Desk                                                        // nil: nobody can speak of a question
	Folder string                                                                 // for the files of a running request
	Wait   time.Duration                                                          // for the caller, and then for the outcome
}

// Serve answers each connection until the listener closes.
func (s *Server) Serve(l net.Listener) error {
	return launcher.Serve(l, func(conn net.Conn) {
		reply, err := s.answer(conn)
		if errors.As(err, new(launcher.Final)) {
			reply = Reply{Findings: []string{err.Error()}}
		} else if err != nil {
			reply = Reply{Error: err.Error()}
		}
		_ = launcher.Send(conn, s.Wait, reply) // a caller that has gone repeats its command
	})
}

func (s *Server) answer(conn net.Conn) (out Reply, err error) {
	var r Request
	user, err := launcher.ReceiveUpTo(maxRequest, conn, s.Wait, &r, slices.Collect(maps.Keys(s.Actors))...)
	if err != nil {
		return out, err
	}
	ctx, stop := context.WithTimeout(context.Background(), s.Wait)
	defer stop()
	if r.Operation == "query" && r.Query != nil {
		a, err := s.Query(ctx, *r.Query)
		out.Sequence, out.Generation = a.Sequence, a.Generation
		if errors.Is(err, query.ErrUnknown) || errors.Is(err, query.ErrNone) || errors.Is(err, query.ErrRestart) {
			out.Refused = err.Error()
			return out, nil
		}
		out.Answer = &a
		return out, err
	}
	if s.Desk != nil && r.Question != nil && commandID.MatchString(r.Command) && slices.Contains(spoken, r.Operation) {
		if words, _ := json.Marshal(r.Question); len(words) > maxWords { // of these types, none fails
			return Reply{Refused: fmt.Sprintf("these words take %d bytes, and at most %d are saved: send fewer", len(words), maxWords)}, nil
		}
		a, err := s.Desk.Say(ctx, store.Command{ID: r.Command, Actor: s.Actors[user], Correlation: r.Command}, r.Operation, *r.Question)
		if attention.Refused(err) {
			return Reply{Refused: err.Error()}, nil
		}
		if a.Rejection != nil {
			out.Refused = a.Rejection.Detail
		}
		out.Disposition, out.Sequence, out.Generation = string(a.Disposition), a.Sequence, a.Generation
		return out, err
	}
	if r.Operation != "bundle.import" || !commandID.MatchString(r.Command) {
		return out, launcher.Final("unknown operation, or no command ID")
	}
	dir, err := os.MkdirTemp(s.Folder, "import-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)
	if err := unpack(dir, r.Files); slices.ContainsFunc(badPath, func(bad error) bool { return errors.Is(err, bad) }) {
		return out, launcher.Final(err.Error())
	} else if err != nil {
		return out, err
	}
	a, err := s.Import(ctx, store.Command{ID: r.Command, Actor: s.Actors[user], Correlation: r.Command}, dir)
	if errors.Is(err, publication.ErrConflict) {
		return out, launcher.Final("this command ID was used for another bundle: import this one with a new command")
	} else if err != nil {
		return out, err
	}
	out = Reply{Disposition: string(a.Disposition), Sequence: a.Sequence, Generation: a.Generation, Package: a.Package, Producer: a.Producer, Unknown: a.Unknown, Unsaved: a.Unsaved,
		Findings: said(a.Findings), Notices: said(a.Notices)}
	if len(out.Findings) == 0 && a.Rejection != nil {
		out.Findings = []string{a.Rejection.Detail}
	}
	return out, nil
}

func said(list []bundle.Diagnostic) (out []string) {
	for _, d := range list {
		out = append(out, d.String())
	}
	return out
}

// unpack writes the files into dir, and nowhere else.
func unpack(dir string, files map[string][]byte) error {
	if len(files) > maxFiles {
		return launcher.Final(fmt.Sprintf("a bundle has at most %d files", maxFiles))
	}
	return admission.Unpack(dir, files)
}
