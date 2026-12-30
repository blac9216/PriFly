//go:build linux

package arms

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	ctx   = context.Background()
	att   = attempttest.ID("att", 3)
	start = attempttest.Start
)

type rig struct {
	*Arms
	keeper *saved.Keeper
	db     *attempttest.DB
}

func begin(t *testing.T) *rig {
	t.Helper()
	db := attempttest.Admitted(t, saved.Types())
	k := &saved.Keeper{Lane: db.Lane, Published: db.Published, Generation: 7, Actor: attempttest.ID("act", 1), Now: func() time.Time { return start }}
	given := t.TempDir()
	if err := os.Chmod(given, 0o700); err != nil {
		t.Fatal(err)
	}
	return &rig{keeper: k, db: db, Arms: &Arms{Keeper: k, Users: saved.Users{First: 20001, Last: 20005}, Actor: k.Actor, Given: given}}
}

func (r *rig) plan(t *testing.T) Plan {
	return Plan{Identity: r.db.Who(t, 3), Kind: "work_item", Expires: start.Add(time.Hour), Allowed: []attempts.Kind{attempts.Result, attempts.Progress}}
}

func (r *rig) launch(t *testing.T) saved.Launch {
	t.Helper()
	l, _, err := r.keeper.Launch(ctx, att)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestALaunchInOrder(t *testing.T) {
	r := begin(t)
	p := r.plan(t)
	if err := r.Launch(ctx, p); err != nil {
		t.Fatal(err)
	}
	c, err := channel.ReadCredentials(filepath.Join(r.Given, att, "credentials"))
	b, _, err2 := r.keeper.Load(ctx, att)
	if err := errors.Join(err, err2); err != nil || c.Identity != p.Identity || c.Identity != b.Identity || sha256.Sum256(c.Secret) != b.SecretDigest || !b.Expires.Equal(p.Expires) || len(b.Allowed) != 2 {
		t.Errorf("%+v, bound %+v, %v", c.Identity, b.Identity, err)
	}
	if l := r.launch(t); l.Step != "CLAIMED" || l.User != 20001 {
		t.Errorf("%+v", l)
	}
	if err := r.Launch(ctx, p); !errors.Is(err, saved.ErrClaimed) {
		t.Error("the same attempt again:", err)
	}
}

// While a step is not published, the next is not taken. A refused one stops the launch, which says where.
func TestNoStepBeforeTheOneThatAllowsIt(t *testing.T) {
	for _, step := range []string{"CLAIMED", "the secret's file"} {
		for _, how := range []string{"held back", "refused"} {
			r := begin(t)
			if r.Keeper = (refusing{r.keeper, r.db, step, how}); step == "the secret's file" {
				r.Given = "/nonexistent"
			}
			err := r.Launch(ctx, r.plan(t))
			_, missing := os.Stat(filepath.Join(r.Given, att))
			if err == nil || !strings.Contains(err.Error(), att+" stopped at "+step+": ") || !os.IsNotExist(missing) {
				t.Errorf("%s %s: %v, the secret's folder: %v", step, how, err, missing)
			}
		}
	}
}

// refusing refuses one step, or lets the storage fail during it.
type refusing struct {
	Keeper
	db        *attempttest.DB
	step, how string
}

func (k refusing) take(ctx context.Context, step string, save func(context.Context) (publication.Answer, error)) (publication.Answer, error) {
	if k.step != step {
		return save(ctx)
	} else if k.how == "refused" {
		return publication.Answer{}, saved.ErrClaimed
	}
	ctx, leave := context.WithCancel(ctx)
	k.db.Port.Fail.Store(&leave)
	return save(ctx)
}

func (k refusing) Claim(ctx context.Context, c store.Command, kind string, b attempts.Binding, u saved.Users) (publication.Answer, error) {
	return k.take(ctx, "CLAIMED", func(ctx context.Context) (publication.Answer, error) { return k.Keeper.Claim(ctx, c, kind, b, u) })
}
