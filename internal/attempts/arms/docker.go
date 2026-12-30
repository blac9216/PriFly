//go:build linux

package arms

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/workerdocker"
	"github.com/blac9216/PriFly/internal/workspaces"
)

var errNoEngine = errors.New("there is no engine for the Workers")

// equip loads the attempt's images, and opens its way to the Workers' engine, if its plan says so.
func (a *Arms) equip(ctx context.Context, p Plan, user int64, keeps []string) error {
	if !p.Docker {
		return nil
	}
	for _, digest := range slices.Sorted(maps.Keys(p.Images)) {
		if err := a.Docker.Load(ctx, digest, p.Images[digest]); err != nil {
			return err
		}
	}
	return a.open(ctx, p.Attempt, user, keeps)
}

// open opens the way that an attempt has by what its saved launch keeps.
func (a *Arms) open(ctx context.Context, attempt string, user int64, keeps []string) error {
	to, place := workerdocker.Access{Attempt: attempt, User: uint32(user)}, workspaces.Place{}
	for _, one := range keeps {
		switch kind, name, _ := strings.Cut(one, "/"); kind + "/" {
		case workerdocker.Image:
			to.Images = append(to.Images, name)
		case "work/":
			place = workspaces.Work(name)
		case "view/":
			place = workspaces.View(name)
		}
	}
	mounts, err := a.Folders.List(place, attempt)
	if err != nil {
		return err
	}
	for _, m := range mounts {
		switch m.Target {
		case workspaces.TreeAt:
			to.Tree = m.Source
		case workspaces.CacheAt:
			to.Cache = m.Source
		}
	}
	return a.Docker.Open(ctx, to)
}

// uses says whether h has a way to the Workers' engine, or had one.
func uses(h held) bool { return slices.Contains(h.Keeps, workerdocker.Uses) }

// reopen opens the way for each attempt that may run and has none, as after a restart.
func (a *Arms) reopen(ctx context.Context, all []held) (err error) {
	for _, h := range all {
		if a.Docker != nil && uses(h) && !h.works && !h.spent() && (h.State == "ADMITTED" || h.State == "RUNNING") {
			err = errors.Join(err, a.open(ctx, h.Attempt.ID, h.User, h.Keeps))
		}
	}
	return err
}

// strip closes h's way to the Workers' engine, and proves that nothing of it is left there.
func (a *Arms) strip(ctx context.Context, h held) error {
	if !uses(h) {
		return nil
	} else if a.Docker == nil {
		return errNoEngine
	}
	return a.Docker.Retire(ctx, h.Attempt.ID)
}

// settle takes away what is on the Workers' engine for nobody. An attempt holds its own until its user is released.
func (a *Arms) settle(ctx context.Context) error {
	if a.Docker == nil {
		return nil
	}
	return a.Docker.Settle(ctx, func() (map[string][]string, error) {
		all, err := a.Keeper.Launches(ctx)
		held := map[string][]string{}
		for _, h := range all {
			held[h.Attempt.ID] = h.Keeps
		}
		return held, err
	})
}
