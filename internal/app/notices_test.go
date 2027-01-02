//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// items are the owner's items in a state, the first one last.
func (k *delivery) items(state string) (out []attention.Item) {
	k.Helper()
	if err := k.Broker.Published.Read(func(v *store.View) error {
		all, err := v.List(k.Context(), "attention_item", state, "", 1000)
		out = make([]attention.Item, len(all))
		for i, raw := range all {
			if err := json.Unmarshal(raw, &out[i]); err != nil {
				return err
			}
		}
		return err
	}); err != nil {
		k.Fatal(err)
	}
	return out
}

// told wants one open item, and that nothing changed it but a start of PriFly.
func (k *delivery) told(what string, says ...string) (i attention.Item) {
	k.Helper()
	open := k.items("OPEN")
	if len(open) != 1 || open[0].Revision != k.starts+1 || open[0].Urgency != "BLOCKING" || open[0].NextAction == "" {
		k.Fatalf("%s: %+v", what, open)
	}
	for _, text := range says {
		if all := open[0].Parts["what_happened"].Facts + open[0].Parts["why_it_matters"].Text; !strings.Contains(all, text) {
			k.Errorf("%s: it doesn't say %q: %s", what, text, all)
		}
	}
	return open[0]
}

func TestTheOwnerLearnsWhatIsUnclear(t *testing.T) {
	k := deliveries(t)
	good, other := k.h.got, accepted(1)
	other.Item = attempttest.ID("wi", 2)
	k.prepared(900, other) // and never sent
	k.h.got = providerops.Outcome{Why: "no reply"}
	k.want("no answer", accepted(1), ErrWaits, 1)
	desk, bad := k.Desk, &attention.Desk{Lane: attempttest.Begin(t, providerops.Types()).Lane, Now: time.Now} // it takes no such command
	if k.Desk = bad; k.look(t.Context()) == nil {
		t.Error("nobody hears that the owner can't be told")
	}
	k.Desk = desk
	k.ok(k.look(t.Context()))
	i := k.told("unclear", "github.candidate_branch (it publishes a branch)", "to "+k.Remote+": ", "no reply", "nothing more for "+k.Remote+" prifly/"+accepted(1).Item)
	if happened := i.Parts["what_happened"]; len(happened.Evidence) != 1 || happened.Evidence[0].Revision != 3 || i.Scope[0].ID != happened.Evidence[0].ID {
		t.Errorf("%+v", i)
	}
	k.Deliveries, k.starts = k.begin(), 1
	k.ok(errors.Join(k.look(t.Context()), k.look(t.Context())))
	k.told("after a restart, once more")
	many := 100 // items of others, more than are read at once
	for n := range many {
		a, err := k.Desk.Raise(t.Context(), store.Command{ID: attempttest.ID("cmd", 1000+n), Actor: k.Broker.Actor, Correlation: "x"}, "factory_check", map[string]string{"found": "x"}, nil,
			attention.Problem{Condition: fmt.Sprint("something else ", n), Scope: i.Scope, Urgency: "INFORMATIONAL", NextAction: "x", Answer: "NONE"})
		k.ok(answered(a, err))
	}
	k.h.got = good
	if desk, k.Desk = k.Desk, bad; k.look(t.Context()) == nil {
		t.Error("nobody hears that it can't end")
	}
	k.Desk = desk
	k.ok(k.look(t.Context()))
	if over := k.items("CLOSED"); len(over) != 1 || over[0].ID != i.ID || !strings.Contains(over[0].Closed.Reason, "it holds it") || len(k.items("OPEN")) != many {
		t.Errorf("%+v, and %d are open", over, len(k.items("OPEN")))
	}
	k.ok(k.raise(t.Context(), unclear+"pob_x", "factory_check", map[string]string{"found": "x"}, []providerops.Obligation{{Kind: i.Scope[0].Kind, ID: i.Scope[0].ID, Revision: 3}}, "x"))
	if k.look(t.Context()) == nil || len(k.items("OPEN")) != many+1 {
		t.Error("nobody knows this outcome, and it ends")
	}
}

func TestTheOwnerLearnsWhatStopped(t *testing.T) {
	k := deliveries(t)
	good, other := k.h.got, accepted(1)
	other.Item = attempttest.ID("wi", 2)
	for i, why := range []string{"one", "two", "three"} {
		if len(k.items("OPEN")) != 0 {
			t.Error("told too early:", i)
		}
		k.h.got = providerops.Outcome{Evidence: "GitHub says " + why}
		_, _ = k.Branch(t.Context(), accepted(2))
	}
	k.want("once more", accepted(2), ErrStopped, tries)
	i := k.told("it stopped", accepted(2).Item, k.Remote, "GitHub says one", "GitHub says two", "GitHub says three")
	if len(i.Scope) != tries || len(i.Parts["what_happened"].Evidence) != tries {
		t.Errorf("%+v", i)
	}
	k.want("and again", accepted(2), ErrStopped, tries)
	k.h.got = good
	k.want("another Work Item", other, nil, tries+1)
	k.want("an older result", accepted(1), ErrOld, tries+1)
	place := gittransport.Scope(k.Remote, accepted(2).Item)
	k.ok(errors.Join(k.look(t.Context()), k.end(t.Context(), stopping(other.Item, place), "x"), k.end(t.Context(), stopping(accepted(2).Item, "x"), "x")))
	k.told("it is still stopped")
	desk, bad := k.Desk, &attention.Desk{Lane: attempttest.Begin(t, providerops.Types()).Lane, Now: time.Now} // it takes no such command
	k.Desk = bad
	if _, err := k.Branch(t.Context(), accepted(3)); err == nil || k.h.sent != tries+1 {
		t.Error("it goes on, though the owner still reads that it stopped:", err)
	}
	k.Desk = desk
	k.want("a later result", accepted(3), nil, tries+2)
	if over := k.items("CLOSED"); len(over) != 1 || over[0].ID != i.ID || len(k.items("OPEN")) != 0 {
		t.Errorf("%+v", over)
	}
	about := []providerops.Obligation{{Kind: "provider_obligation", ID: i.Scope[0].ID, Revision: 1}}
	for n, why := range []string{"other words", "and others", "and others"} {
		about[0].Revision += int64(n / 2) // the same words about something else
		k.ok(k.raise(t.Context(), "x", "provider_stopped", map[string]string{"item": "x", "place": "x", "why": why}, about, "x"))
		if open := k.items("OPEN"); len(open) != 1 || open[0].Revision != int64(n+1) {
			t.Errorf("%+v", open)
		}
	}
	facts := map[string]string{"item": "x", "place": "x", "why": "new words"}
	k.Desk = bad
	lost := k.raise(t.Context(), "x", "provider_stopped", facts, about, "x")
	k.Desk = desk
	k.ok(k.raise(t.Context(), "x", "provider_stopped", facts, about, "x"))
	if open := k.items("OPEN"); lost == nil || len(open) != 1 || open[0].Revision != 4 {
		t.Errorf("what couldn't be told counts as told: %+v, %v", open, lost)
	}
	k.ok(k.end(t.Context(), "x", "somebody else closed it"))
	k.ok(k.raise(t.Context(), "x", "provider_stopped", facts, about, "x"))
	if open := k.items("OPEN"); len(open) != 1 || open[0].Revision != 1 {
		t.Errorf("it lasts, and isn't told again: %+v", open)
	}
	gone, leave := context.WithCancel(t.Context())
	k.db.Port.Fail.Store(&leave) // the storage fails, and then the caller goes
	if k.end(gone, "x", "x") == nil {
		t.Error("it is not published, and nobody hears of it")
	}
}
