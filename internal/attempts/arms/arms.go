//go:build linux

// Package arms launches a Worker Attempt, one published step after the other (C4), and says after a lost reply or a
// restart what became of it. It sends nothing twice. Only Retire takes anything away.
package arms

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/internal/workerdocker"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// Keeper is what this package needs of saved.Keeper.
type Keeper interface {
	Claim(ctx context.Context, c store.Command, kind string, b attempts.Binding, users saved.Users) (publication.Answer, error)
	Launches(ctx context.Context) ([]saved.Held, error)
	Launch(ctx context.Context, attempt string) (saved.Launch, bool, error)
	Step(ctx context.Context, c store.Command, attempt, step string, said saved.Said) (publication.Answer, error)
	Cancel(ctx context.Context, c store.Command, attempt, reason string) (publication.Answer, error)
	Close(ctx context.Context, c store.Command, attempt, step string) (publication.Answer, error)
	End(ctx context.Context, c store.Command, attempt, removed string) (publication.Answer, error)
	Release(ctx context.Context, c store.Command, attempt string) (publication.Answer, error)
	Unclaimed(ctx context.Context) ([]string, error)
	Forget(attempt string)
}

// Launcher is what it needs of launcher.Launcher.
type Launcher interface {
	Create(ctx context.Context, spec launcher.Spec, item, view string) (launcher.Container, error)
	Permit(ctx context.Context, attempt, id string) error
	List(ctx context.Context) ([]launcher.Container, error)
	Remove(ctx context.Context, attempt, id string) error
	GiveBack(ctx context.Context, attempt, item, view string, user uint32) error
}

// Folders is what it needs of workspaces.Folders. Its Root is the folder that holds Given, as the engine sees it. What
// is made there is PriFly's own while no attempt has it.
type Folders interface {
	List(p workspaces.Place, attempt string) ([]launcher.Mount, error)
	Make(ctx context.Context, p workspaces.Place, repo, commit string) error
	Remove(p workspaces.Place) error
}

// Panes is what it needs of herdr.Remote.
type Panes interface {
	Start(ctx context.Context, attempt, id string) (herdr.Pane, error)
	Look(ctx context.Context, p herdr.Program) (now herdr.Watched, text herdr.Untrusted, cut bool, err error)
	List(ctx context.Context) ([]herdr.Pane, error)
	Close(ctx context.Context, p herdr.Program) error
}

// Docker is what it needs of workerdocker.Doors, the way to the Workers' own engine.
type Docker interface {
	Load(ctx context.Context, digest string, open func() (io.ReadCloser, error)) error
	Open(ctx context.Context, to workerdocker.Access) error
	Retire(ctx context.Context, attempt string) error
	Settle(ctx context.Context, held workerdocker.Held) error
}

var (
	// ErrStopped refuses every launch. Stopped says why.
	ErrStopped  = errors.New("no attempt is launched now")
	errNoEngine = errors.New("there is no engine for the Workers")
	// ErrNever says that an attempt which nobody has launched can't be launched later either. Drop ends it.
	ErrNever = errors.New("it can never be launched")
)

// Arms launches attempts and settles what became of them.
type Arms struct {
	Keeper   Keeper
	Launcher Launcher
	Panes    Panes
	Users    saved.Users
	Actor    string
	Given    string // the private folder that holds one folder for each attempt
	Folders  Folders
	Docker   Docker        // nil without an engine for the Workers
	Settle   time.Duration // how long a start that got every reply may take to be seen
	Now      func() time.Time

	looking sync.Mutex // held during a look, and while an attempt is ended
	mu      sync.Mutex
	going   map[string]time.Time // the attempts that are launched now, and until when one that was may be not seen
	looked  bool                 // it is known what was there once
	strange []string             // the containers that no saved step allows
}

// Plan is one attempt to launch.
type Plan struct {
	attempts.Identity
	Kind    string // what kind of record its subject is
	Expires time.Time
	Allowed []attempts.Kind
	Spec    launcher.Spec // without the container's name, labels, user and mounts
	View    bool          // it gets clean folders of its own, and not those of its Work Item
	Repo    string        // PriFly's own copy of the repository
	Commit  string        // what new folders hold. A Work Item's are made once, and stay as its last attempt left them
	// Docker lets it use the Workers' engine, and there these images: each one's archive, by the image's digest.
	Docker bool
	Images map[string]func() (io.ReadCloser, error)
}

// Launch takes an attempt from its claim to the start of its pane. Its error names the step where it stopped.
// A launch that stopped is never continued, also not by a new controller: its secret was only in memory, or is in a
// file that may be incomplete. What became of it, a Look says.
func (a *Arms) Launch(ctx context.Context, p Plan) (err error) {
	if !a.begin(p.Attempt) {
		return fmt.Errorf("the launch of %s goes on already", p.Attempt)
	}
	defer func() { a.end(p.Attempt, err == nil) }()
	secret, b := attempts.Bind(p.Identity, p.Expires, p.Allowed...)
	spec, item, view, settings, made := p.Spec, "", "", "", launcher.Container{}
	user, keeps := int64(0), []string(nil)
	save := func(step string, said saved.Said) error { return a.save(ctx, p.Attempt, step, said) }
	for _, step := range []struct {
		name string
		take func() error
	}{
		{"CLAIMED", func() error {
			if why := a.Stopped(); why != "" {
				return fmt.Errorf("%w: %s", ErrStopped, why)
			} else if p.Docker && a.Docker == nil {
				return errNoEngine
			}
			return released(a.Keeper.Claim(ctx, a.command(p.Attempt), p.Kind, b, a.Users))
		}},
		{"the secret's file", func() error { return channel.WriteCredentials(a.Given, p.Attempt, secret, p.Identity) }},
		{"CREATE_ARMED", func() (err error) {
			if spec, item, view, settings, user, err = a.asked(ctx, p); err != nil {
				return err
			}
			if item != "" {
				keeps, err = []string{"work/" + item}, a.Folders.Make(ctx, workspaces.Work(item), p.Repo, p.Commit)
			} else if view != "" {
				keeps, err = []string{"view/" + view}, a.Folders.Make(ctx, workspaces.View(view), p.Repo, p.Commit)
			}
			if err != nil && (item == "" || !errors.Is(err, fs.ErrExist)) {
				return err
			}
			if p.Docker {
				keeps = append(keeps, workerdocker.Uses)
				for _, digest := range slices.Sorted(maps.Keys(p.Images)) {
					keeps = append(keeps, workerdocker.Image+digest)
				}
			}
			return save("CREATE_ARMED", saved.Said{Keeps: keeps, Create: &saved.Create{Name: spec.Name, Labels: []string{launcher.AttemptLabel + "=" + p.Attempt}, Settings: settings}})
		}},
		{"the create", func() (err error) {
			if made, err = a.Launcher.Create(ctx, spec, item, view); err == nil && made.Digest() != settings {
				err = fmt.Errorf("container %s is not the one that was asked for", made.ID)
			}
			return err
		}},
		{"CREATE_OBSERVED", func() error { return save("CREATE_OBSERVED", saved.Said{Container: made.ID}) }},
		{"its Docker", func() error { return a.equip(ctx, p, user, keeps) }}, // what is saved by now keeps the images, and names a container that can be proved gone
		{"START_ARMED", func() error { return save("START_ARMED", saved.Said{}) }},
		{"the permit", func() error { return a.Launcher.Permit(ctx, p.Attempt, made.ID) }},
		{"the pane", func() error { _, err := a.Panes.Start(ctx, p.Attempt, made.ID); return err }},
	} {
		if err := step.take(); err != nil {
			return fmt.Errorf("the launch of %s stopped at %s: %w", p.Attempt, step.name, err)
		}
	}
	return nil
}

func (a *Arms) begin(attempt string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.goes(attempt) {
		return false
	} else if a.going == nil {
		a.going = map[string]time.Time{}
	}
	a.going[attempt] = time.Time{}
	return true
}

func (a *Arms) end(attempt string, inOrder bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if delete(a.going, attempt); inOrder {
		a.going[attempt] = a.Now().Add(a.Settle)
	}
}

// goes says whether the attempt is launched now, or was in good order and may still be not seen. a.mu is held.
func (a *Arms) goes(attempt string) bool {
	until, found := a.going[attempt]
	if found && !until.IsZero() && !a.Now().Before(until) {
		delete(a.going, attempt)
		return false
	}
	return found
}

// asked is what to ask the launcher for, under the user of the published claim, and the digest of the container that it
// makes. The launcher adds the mounts, so they are only in the digest.
func (a *Arms) asked(ctx context.Context, p Plan) (spec launcher.Spec, item, view, settings string, user int64, err error) {
	all, err := a.Keeper.Launches(ctx)
	i := slices.IndexFunc(all, func(h saved.Held) bool { return h.Attempt.ID == p.Attempt })
	if i < 0 {
		return spec, "", "", "", 0, errors.Join(err, errors.New("its claim was not read"))
	}
	place := workspaces.Place{}
	if p.View {
		view, place = p.Attempt, workspaces.View(p.Attempt)
	} else if item = all[i].WorkItem; item != "" {
		place = workspaces.Work(item)
	}
	spec = p.Spec
	spec.Name, spec.User, spec.Labels = "prifly-"+p.Attempt, fmt.Sprintf("%d:%[1]d", all[i].User), map[string]string{launcher.AttemptLabel: p.Attempt}
	if p.Docker {
		spec.Env = append(slices.Clone(spec.Env), "DOCKER_HOST=unix://"+workspaces.GivenAt+"/"+workerdocker.Socket)
	}
	whole := spec
	whole.Mounts, err = a.Folders.List(place, p.Attempt)
	return spec, item, view, whole.Made().Digest(), all[i].User, err
}

func (a *Arms) save(ctx context.Context, attempt, step string, said saved.Said) error {
	return released(a.Keeper.Step(ctx, a.command(attempt), attempt, step, said))
}

// released makes an error of a step that is not published: the next one may not be taken then.
func released(got publication.Answer, err error) error {
	if err == nil && got.Disposition != publication.Released {
		err = errors.New("the step is not published: " + string(got.Disposition))
	}
	return err
}

func (a *Arms) command(attempt string) store.Command {
	var id [16]byte
	rand.Read(id[:]) // never fails: the program stops if the system gives no random bytes
	return store.Command{ID: "cmd_" + hex.EncodeToString(id[:]), Actor: a.Actor, Correlation: attempt}
}
