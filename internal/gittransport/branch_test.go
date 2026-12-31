//go:build linux

package gittransport

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

var item, source = attempttest.ID("wi", 1), store.Ref{Kind: "work_item", ID: attempttest.ID("wi", 1), Revision: 1}

type desk struct {
	*github
	b    *providerops.Broker
	d    *attempttest.DB
	base string
	n    int
}

func onDesk(t *testing.T) *desk {
	g, base := there(t)
	d := attempttest.Begin(t, providerops.Types())
	b := &providerops.Broker{Book: &providerops.Book{Lane: d.Lane, Published: d.Published, Generation: 7, Actor: "act_00000000000000000000000000000001"}}
	return &desk{github: g, b: b, d: d, base: base}
}

// prepare prepares the publication of a commit as an item's branch, which is said to hold before.
func (k *desk) prepare(item, at, before string, paths ...string) (id string, err error) {
	k.n++
	return k.c.Publish(ctx, k.b.Book, store.Command{ID: attempttest.ID("cmd", 100+k.n), Actor: k.b.Actor, Correlation: "x"}, "app", item,
		source, k.tree, Candidate{at, k.base, before, paths})
}

func TestWhatIsPrepared(t *testing.T) {
	k := onDesk(t)
	at := k.commit("src/a.go", "x\n")
	next := k.commit("src/a.go", "y\n")
	worker{t, k.c.Dir}.git("fetch", "-q", k.tree, next+":refs/provider/next")
	for _, c := range [][3]string{{item, "", "docs/"}, {item, next, "src/"}, // not its files, or not what comes after the branch
		{"main", "", "src/"}, {"x" + item, "", "src/"}, {item + "0", "", "src/"}, {item + "/x", "", "src/"}, {"wi_" + strings.Repeat("A", 32), "", "src/"}} {
		if _, err := k.prepare(c[0], at, c[1], c[2]); err == nil || errors.Is(err, ErrRefused) != (c[0] == item) {
			t.Error(c, err)
		}
	}
	id, err := k.prepare(item, at, "", "src/")
	k.must(err)
	if _, err := k.prepare(item, at, "", "src/"); !errors.Is(err, providerops.ErrConflict) {
		t.Error("the same branch again:", err)
	}
	all, err := k.b.Open(ctx)
	k.must(err)
	var p push
	k.must(json.Unmarshal([]byte(all[0].Payload), &p))
	want := providerops.Operation{Profile: Branches, Identity: "app", Target: k.c.Remote, Conflict: k.c.Remote + " prifly/" + item, Source: source, Payload: all[0].Payload}
	if len(all) != 1 || all[0].ID != id || all[0].Operation != want || p != (push{"prifly/" + item, at, "", p.Pack}) || p.Pack < 100 {
		t.Errorf("%+v", all)
	}
	id, err = k.prepare(attempttest.ID("wi", 2), at, k.base, "src/") // another branch
	k.must(err)
	all, err = k.b.Open(ctx)
	k.must(err)
	for _, o := range all {
		if k.must(json.Unmarshal([]byte(o.Payload), &p)); o.ID == id && (p.Before != k.base || o.Source != source) {
			t.Errorf("%+v", o)
		}
	}
	if k.pushes.Load() != 0 {
		t.Error("something was sent")
	}
}
