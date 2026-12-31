// Package api is priflyd's local door for the prifly command: one request and one reply on each
// connection to a Unix socket. The system says who asks, so a request carries no credential. It releases
// and approves nothing: what the owner decides has another door.
package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// Request asks for one operation. The prifly command writes it.
type Request struct {
	Operation string            `json:"operation"` // "bundle.import"
	Command   string            `json:"command"`
	Files     map[string][]byte `json:"files"` // bundle.json, and each file that it names, by path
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
}

const (
	maxFiles   = 10_000
	maxRequest = 12 << 20 // bytes: what an import saves at most, as the request writes it
)

var commandID = regexp.MustCompile(`^cmd_[0-9a-f]{32}$`)

// badPath are the errors of unpack that a file's path causes, and not the disk.
var badPath = []error{syscall.EINVAL, syscall.ENOTDIR, syscall.EISDIR, syscall.EEXIST, syscall.ENAMETOOLONG}

// Server answers requests.
type Server struct {
	Actors map[uint32]string                                                      // the actor that each user of the system may ask as
	Import func(context.Context, store.Command, string) (admission.Answer, error) // an Importer's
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
	ctx, stop := context.WithTimeout(context.Background(), s.Wait)
	defer stop()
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
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for name, b := range files {
		if !fs.ValidPath(name) {
			return fmt.Errorf("%q is no path in a bundle: %w", name, syscall.EINVAL)
		}
		if err := errors.Join(root.MkdirAll(path.Dir(name), 0o700), root.WriteFile(name, b, 0o600)); err != nil {
			return err
		}
	}
	return nil
}
