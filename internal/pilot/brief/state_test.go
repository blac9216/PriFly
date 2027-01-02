package brief

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/query"
)

var ctx = context.Background()

// changing has two pages of READY and none of RUNNING. Something newer is published before the n-th request, for each n in at.
type changing struct {
	at         []int
	asked, now int
	restored   int64
}

func (c *changing) Ask(_ context.Context, q query.Ask) (query.Answer, error) {
	if c.asked++; slices.Contains(c.at, c.asked) {
		c.now++
	}
	a := query.Answer{Sequence: int64(c.now) * (1 - c.restored), Generation: int64(c.now) * c.restored}
	row := func(id string) []query.Row { return []query.Row{{ID: fmt.Sprint(q.Kind, id, c.now)}} }
	switch {
	case q.State == "READY" && q.After == "":
		a.Rows, a.Next = row("a"), "2"
	case q.State == "READY":
		a.Rows = row("b")
	}
	return a, nil
}

func TestWhatChangesIsReadAgain(t *testing.T) {
	read := func(c *changing) (said string, err error) {
		return said, together(ctx, c, func(s *state) error {
			rows, err := s.list(ctx, "k", "READY", "RUNNING")
			said = fmt.Sprint(len(rows), rows)
			if err == nil {
				_, err = s.Ask(ctx, query.Ask{Kind: "k", ID: "1"})
			}
			return err
		})
	}
	for _, restored := range []int64{0, 1} { // a restored copy may have the same sequence in another generation
		for n, want := range []int{4, 6, 7, 8} { // a change before the first request is nothing to it, and any later one is noticed at once
			c := &changing{at: []int{n + 1}, restored: restored}
			if said, err := read(c); err != nil || c.asked != want || strings.Count(said, "ka1") != 1 || strings.Count(said, "kb1") != 1 || !strings.HasPrefix(said, "2 ") {
				t.Errorf("a change before request %d, %d requests: %v %s", n+1, c.asked, err, said)
			}
		}
	}
	c := &changing{}
	for n := range 9999 {
		c.at = append(c.at, n)
	}
	if _, err := read(c); !errors.Is(err, query.ErrRestart) || !strings.Contains(err.Error(), "changed each time") || c.asked != 2*tries {
		t.Errorf("%v after %d requests", err, c.asked)
	}
}

func TestWhatAQuestionIsAboutIsNotCalledWaiting(t *testing.T) {
	question := query.Answer{Rows: []query.Row{{Scope: []query.Ref{{Kind: "work_item", ID: "wi_1"}, {Kind: "project", ID: "prj_1"}}}}}
	if got := Waits(nil).say(question); got != "PriFly can't tell yet which work waits. The question is about work_item wi_1, project prj_1" {
		t.Error(got)
	}
}

func TestWhatDoesNotFitIsCounted(t *testing.T) {
	rows := slices.Repeat([]string{strings.Repeat("x", 98)}, 201)
	if got := string(fit(rows, "ask")); strings.Count(got, "x\n") != 200 || !strings.HasSuffix(got, "\n1 more don't fit here: ask") {
		t.Error(got[len(got)-200:])
	}
}
