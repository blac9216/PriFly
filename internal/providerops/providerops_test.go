package providerops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	ctx = context.Background()
	tid = attempttest.ID
	one = ProfileID{"stand-in", 1}
)

func book(d *attempttest.DB) *Book {
	return &Book{Lane: d.Lane, Published: d.Published, Generation: 7, Actor: tid("act", 1)}
}

func command(n int) store.Command {
	return store.Command{ID: tid("cmd", n), Actor: tid("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)}
}

func operation(conflict string) Operation {
	return Operation{Profile: one, Identity: "app", Target: "repository", Conflict: conflict, Source: store.Ref{Kind: "work_item", ID: tid("wi", 1), Revision: 1}, Payload: "make it"}
}

// at is the published step of an obligation.
func at(t *testing.T, b *Book, id string) string { return saved(t, b, id).Step }

func saved(t *testing.T, b *Book, id string) (o Obligation) {
	if err := b.Published.Read(func(v *store.View) error {
		raw, _, err := v.Record(ctx, id)
		return errors.Join(err, json.Unmarshal(raw, &o))
	}); err != nil {
		t.Error(err)
	}
	return o
}

func TestABook(t *testing.T) {
	d := attempttest.Begin(t, Types())
	b := book(d)
	id, err := b.Prepare(ctx, command(10), operation("a"))
	again, err2 := b.Prepare(ctx, command(10), operation("a"))
	other, err3 := b.Prepare(ctx, command(11), operation("A")) // another scope
	if err := errors.Join(err, err2, err3); err != nil || again != id || other == id {
		t.Fatal(id, again, other, err)
	}
	if _, err := b.Prepare(ctx, command(12), operation("a")); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), id) {
		t.Error("prepared holds nothing:", err)
	}
	all, err := b.Open(ctx)
	if err != nil || len(all) != 2 || all[0].ID > all[1].ID || all[0].Operation != operation(all[0].Conflict) || all[0].PayloadDigest != digest("make it") || all[0].Generation != 7 {
		t.Error(all, err)
	}
	for _, o := range []Operation{operation("c"), {Profile: one, Identity: "app", Target: "repository", Conflict: "a", Source: all[0].Source, Payload: "make another"}, {Profile: one, Identity: "app", Target: "another", Conflict: "a", Source: all[0].Source, Payload: "make it"}} {
		if _, err := b.Prepare(ctx, command(10), o); !errors.Is(err, publication.ErrConflict) {
			t.Error("the same command for something else:", err)
		}
	}
	b.Generation = 6
	if err := b.Withdraw(ctx, id, "why"); !errors.Is(err, ErrGeneration) || at(t, b, id) != Prepared {
		t.Error("an earlier generation:", err)
	}
	b.Generation = 8
	if err := b.Withdraw(ctx, id, "why"); err != nil || at(t, b, id) != Failed || saved(t, b, id).Evidence != "it was never armed: why" {
		t.Error(err, saved(t, b, id))
	}
	if err := b.Withdraw(ctx, id, "why"); !errors.Is(err, store.ErrStep) {
		t.Error("withdrawn twice:", err)
	}
	if err := b.step(ctx, other, func(_ *store.View, o *Obligation) error { o.Step, o.ArmedBy = Armed, 8; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.Withdraw(ctx, other, "why"); !errors.Is(err, store.ErrStep) {
		t.Error("withdrawn although it may have been sent:", err)
	}
	b.Generation = 7
	if err := b.Withdraw(ctx, other, "why"); !errors.Is(err, ErrGeneration) {
		t.Error("the generation before the one that armed it:", err)
	}
	b.Generation = 8
	if err := b.step(ctx, other, func(_ *store.View, o *Obligation) error { o.Step, o.Unknown = Unknown, "no reply"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Prepare(ctx, command(14), operation("A")); !errors.Is(err, ErrConflict) {
		t.Error("an unknown outcome frees the scope:", err)
	}
	if err := b.step(ctx, other, func(_ *store.View, o *Obligation) error { o.Step, o.Evidence = Succeeded, "seen"; return nil }); err != nil {
		t.Fatal(err)
	}
	if all, err := b.Open(ctx); err != nil || len(all) != 0 {
		t.Error("withdrawn and proved, and still open:", all, err)
	}
	for _, id := range []string{tid("pob", 9), tid("wi", 1)} {
		if err := b.step(ctx, id, func(*store.View, *Obligation) error { t.Error("asked about", id); return nil }); !errors.Is(err, store.ErrStep) {
			t.Error("one that is not there:", err)
		}
	}
	if _, err := b.Prepare(ctx, command(13), operation("a")); err != nil {
		t.Error("the scope is not free again:", err)
	}
	gone, leave := context.WithCancel(ctx)
	d.Port.Fail.Store(&leave) // the storage fails, and then the caller goes
	if _, err := b.Prepare(gone, command(15), operation("c")); err == nil {
		t.Error("it is not published, and nobody hears of it")
	}
}
