package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/store"
)

// Body is the content of an artifact that a command's records name.
type Body struct {
	MediaType string
	Bytes     []byte
}

// Uploads stores an artifact and proves it: *artifacts.Uploads.
type Uploads interface {
	Put(ctx context.Context, mediaType string, body []byte, check func(context.Context) error) (artifacts.Proof, error)
}

// Cancelled is why a command is rejected that the owner cancelled.
const Cancelled = "CANCELLED"

var errRejected = errors.New("the command is rejected as things are")

// SubmitStored is Submit for a command whose records name external artifacts. bodies holds them by digest. They are
// uploaded before the command enters the lane, so a slow one holds up nobody else. decide is asked against published
// state before the first upload and before each send of one, and again in the lane: a command that is refused uploads
// nothing more. Outside the lane it has 2 s each time, and may run on by itself after them. If the same
// command was saved meanwhile, its answer comes instead of an error. One that the owner cancels meanwhile is saved as rejected. This is the only place that makes a write's proofs.
func (l *Lane) SubmitStored(ctx context.Context, c store.Command, bodies map[string]Body, up Uploads, decide Decide) (Answer, error) {
	if a, found, err := l.settled(ctx, c); found || err != nil {
		return a, err
	}
	kind, known := l.types[c.Type]
	if !known || l.holding(c.ID) != nil {
		return l.Submit(ctx, c, decide)
	}
	fail := func(err error) (Answer, error) {
		if _, saved, unknown := l.db.Result(context.WithoutCancel(ctx), c.ID); !saved && unknown == nil {
			return l.stopped(ctx, c, err)
		}
		return l.Submit(ctx, c, func(*store.View) (store.Write, error) { return store.Write{}, err })
	}
	var proofs []store.Artifact
	for {
		proved := proofs // a question that was given up may still read it
		need, err := l.missing(ctx, c, decide, proved)
		if errors.Is(err, errRejected) || err == nil && need == nil {
			break // the lane decides again, and saves the rejection if it stands
		} else if err != nil {
			return fail(err)
		}
		if kind.ForgetsRejections {
			return Answer{}, fmt.Errorf("%s: a command that waits for a file can be cancelled, and this type's rejections aren't kept", c.Type)
		}
		body := bodies[need.Digest]
		if sum := sha256.Sum256(body.Bytes); body.MediaType == "" || hex.EncodeToString(sum[:]) != need.Digest || int64(len(body.Bytes)) != need.Size {
			return fail(fmt.Errorf("%w: artifact %s was not handed over with its type, or has not %d bytes", store.ErrUnproved, need.Digest, need.Size))
		}
		p, err := up.Put(ctx, body.MediaType, body.Bytes, func(ctx context.Context) error {
			still, err := l.missing(ctx, c, decide, proved)
			if err == nil && (still == nil || *still != *need) {
				err = errRejected // it needs something else by now
			}
			return err
		})
		var cancelled *artifacts.Cancelled
		if errors.Is(err, errRejected) {
			continue
		} else if errors.As(err, &cancelled) {
			defer cancelled.Over()
			return l.submit(ctx, c, func(*store.View) (store.Write, error) {
				return store.Write{Rejected: &store.Rejection{Reason: Cancelled, Detail: "The owner cancelled it while its file waited to be stored.", NextAction: "Send a new command if it is wanted after all."},
					Events: []store.Event{{ID: name("evt"), Type: "command.cancelled", TypeVersion: 1, Subject: store.Ref{Kind: "command_result", ID: c.ID, Revision: 1}}}}, nil
			}, l.tickets.Take) // cancelling is control work, so no storage limit stops it
		} else if err != nil {
			return fail(err)
		}
		if store.Artifact(p) != *need {
			return fail(fmt.Errorf("%w: %+v was stored, and the record names %+v", store.ErrUnproved, p, *need))
		}
		proofs = append(proofs, *need)
	}
	return l.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		w, err := decide(v)
		needs := w.Needs()
		for _, p := range proofs {
			if slices.Contains(needs, p) {
				w.Proofs = append(w.Proofs, p)
			}
		}
		return w, err
	})
}

// missing is the first artifact that the command needs as things are published, and that nobody has proved yet.
func (l *Lane) missing(ctx context.Context, c store.Command, decide Decide, proofs []store.Artifact) (*store.Artifact, error) {
	found := make(chan *store.Artifact, 1)
	err := artifacts.Ask(ctx, func(ctx context.Context) error {
		return l.snapshot.Read(func(v *store.View) error {
			w, err := decide(v)
			if err != nil {
				return err
			} else if w.Rejected != nil {
				return errRejected
			}
			for _, need := range w.Needs() {
				if slices.Contains(proofs, need) {
					continue
				}
				if there, err := v.Proved(ctx, need.Location); err != nil {
					return err
				} else if !there {
					if err := l.admits(ctx, v, c); err != nil {
						return err
					}
					found <- &need
					return nil
				}
			}
			found <- nil
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return <-found, nil
}
