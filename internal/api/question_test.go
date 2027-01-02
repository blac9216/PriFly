package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

func TestPilotMayOnlySpeakOfQuestions(t *testing.T) {
	ctx, factory, pilot := context.Background(), attempttest.ID("act", 1), attempttest.ID("act", 2)
	db := attempttest.Begin(t, attention.Types())
	now := func() time.Time { return attempttest.Start }
	desk, reader := &attention.Desk{Lane: db.Lane, Now: now}, &query.Reader{Published: db.Published, Generation: 7, Now: now}
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go (&Server{Actors: map[uint32]string{uint32(os.Getuid()): pilot}, Desk: desk, Query: reader.Ask, Folder: t.TempDir(), Wait: 20 * time.Second}).Serve(l)
	n := 100
	command := func() string { n++; return attempttest.ID("cmd", n) }
	a, err := desk.Raise(ctx, store.Command{ID: command(), Actor: factory, Correlation: "test"}, "factory_check", map[string]string{"found": "it is too large"}, nil,
		attention.Problem{Condition: "too large", Scope: []attention.Ref{{Kind: "work_item", ID: attempttest.ID("wi", 1)}}, Urgency: "BLOCKING", NextAction: "n", Answer: "NEEDED"})
	if err != nil || len(a.Changed) == 0 {
		t.Fatal(a, err)
	}
	item := a.Changed[0].ID
	var saved string // the last one that was read, whole
	// read gives the open questions, or one, in the words that are saved.
	read := func(id string) (all []query.Row, i attention.Item, sequence int64) {
		t.Helper()
		got := ask(t, socket, Request{Operation: "query", Query: &query.Ask{Kind: "attention_item", ID: id}})
		if got.Answer == nil {
			t.Fatal(got)
		}
		if id != "" {
			saved, err = string(got.Answer.Record), json.Unmarshal(got.Answer.Record, &i)
		}
		return got.Answer.Rows, i, got.Sequence + got.Answer.Sequence
	}
	question := func(revision int, more string) string {
		return fmt.Sprintf(`,"question":{"item":%q,"revision":%d%s}`, item, revision, more)
	}
	say := func(operation, more string) Reply {
		return ask(t, socket, fmt.Sprintf(`{"operation":%q,"command":%q%s}`, operation, command(), more))
	}
	const seen = `,"question":{"condition":"slow","scope":[{"kind":"work_item","id":"wi_00000000000000000000000000000001"}],"urgency":"INFORMATIONAL","next_action":"n","answer":"NONE","parts":{"what_happened":{"facts":"it is slow","evidence":[]%s}}}`
	for _, c := range [][2]string{
		{"attention.not_clear", question(1, `,"reply":"which?"`)},
		{"attention.reword", question(2, `,"parts":{"needed":{"text":"Say A or B."}}`)},
		{"attention.observe", fmt.Sprintf(seen, "")},
	} {
		if a := say(c[0], c[1]); a.Disposition != "RELEASED" || a.Refused+a.Error != "" || a.Sequence == 0 {
			t.Errorf("%s: %+v", c[0], a)
		}
		if _, i, _ := read(item); c[0] == "attention.not_clear" && (i.Unclear == nil || i.Unclear.By.ID != pilot || i.Unclear.Reply != "which?") {
			t.Errorf("the reply isn't Pilot's: %+v", i)
		}
	}
	rows, i, before := read(item)
	if i.Parts["needed"].Author.Sender.ID != pilot || i.Parts["needed"].Text != "Say A or B." || i.State != "OPEN" || i.Revision != 3 || i.Unclear != nil {
		t.Errorf("not reworded in Pilot's name: %+v %+v", rows, i)
	}
	all, _, _ := read("")
	observed := ""
	for _, r := range all {
		if r.Source == "OBSERVATION" {
			observed = r.ID
		}
	}
	if _, i, _ := read(observed); len(all) != 2 || i.Author.Sender.ID != pilot {
		t.Errorf("not Pilot's observation: %+v, %+v", i, all)
	}

	// What Pilot noted is over once Pilot says so, and why. A question isn't.
	ended := func(item, why string) Reply {
		return say("attention.end", fmt.Sprintf(`,"question":{"item":%q,"revision":1,"reply":%q}`, item, why))
	}
	if a, b := ended(observed, ""), ended(item, "over"); a.Refused == "" || b.Refused != attention.ErrSource.Error() || a.Disposition+b.Disposition != "" {
		t.Errorf("ended without a reason, or a question: %+v, %+v", a, b)
	}
	if _, i, now := read(observed); i.State != "OPEN" || now != before {
		t.Errorf("a refusal ended it: %+v", i)
	}
	if a := ended(observed, "it is fast again"); a.Disposition != "RELEASED" {
		t.Errorf("%+v", a)
	}
	if _, i, _ := read(observed); i.State != "CLOSED" || i.Closed.Reason != "it is fast again" || !strings.Contains(strings.ReplaceAll(saved, " ", ""), fmt.Sprintf(`"provenance":{"actor":{"id":%q`, pilot)) {
		t.Errorf("not ended in Pilot's name: %s", saved)
	}
	_, _, before = read("")

	other := fmt.Sprintf(`,"author":{"sender":{"kind":"actor","id":%q}}`, factory)
	for _, c := range []struct{ operation, more, why string }{
		{"attention.reword", question(1, `,"parts":{"needed":{"text":"old"}}`), attention.ErrStale.Error()},
		{"attention.reword", question(3, `,"parts":{"needed":{"text":"x"`+other+`}}`), attention.ErrAuthor.Error()},
		{"attention.observe", fmt.Sprintf(seen, other), attention.ErrAuthor.Error()},
		{"attention.reword", question(3, `,"parts":{"unheard":{"text":"x"}}`), "unheard"},
		{"attention.reword", question(3, fmt.Sprintf(`,"parts":{"needed":{"text":"%s<"}}`, strings.Repeat("<", 10_950))), "at most 65536 are saved"},
	} {
		if a := say(c.operation, c.more); !strings.Contains(a.Refused, c.why) || a.Disposition != "" {
			t.Errorf("%s%s: %+v", c.operation, c.more, a)
		}
	}
	for _, operation := range []string{"attention.raise", "attention.close", "attention.allow", "release.ask", "release.confirm", "release.list", "command.cancel", "factory.create", "takeover.begin", "upgrade", "risk.accept", "nothing"} {
		for _, more := range []string{"", question(3, `,"reply":"r"`), strings.ReplaceAll(question(1, `,"reply":"r"`), item, observed)} {
			if a := say(operation, more); len(a.Findings) != 1 || !strings.Contains(a.Findings[0], "unknown operation") || a.Disposition != "" {
				t.Errorf("%s: %+v", operation, a)
			}
		}
	}
	for _, operation := range spoken {
		for _, a := range []Reply{say(operation, ""), ask(t, socket, Request{Operation: operation, Command: "x" + id, Question: &attention.Words{Item: item}})} {
			if len(a.Findings) != 1 || a.Disposition != "" {
				t.Errorf("%s without words, or a command ID: %+v", operation, a)
			}
		}
	}
	again := ask(t, socket, fmt.Sprintf(`{"operation":"attention.not_clear","command":%q%s}`, attempttest.ID("cmd", 102), question(1, `,"reply":"where?"`)))
	if _, _, after := read(""); after != before || !strings.Contains(again.Refused, publication.ErrConflict.Error()) {
		t.Errorf("a refusal saved something, or the first command's ID was taken for other words: %+v", again)
	}

	// The longest words, of a sign that an answer writes with six bytes, leave a question and a page of 50 readable.
	long := strings.Repeat("<", 10_800)
	for n, part := range []string{"needed", "background", "why_it_matters"} {
		say("attention.reword", question(3+n, fmt.Sprintf(`,"parts":{%q:{"text":%q}}`, part, long)))
	}
	for n := range 50 {
		say("attention.observe", strings.Replace(fmt.Sprintf(seen, ""), "slow", fmt.Sprint(n, long), 1))
	}
	read(item)
	all, _, _ = read("")
	if b, _ := json.Marshal(all); len(all) != 50 || len(b) < 49*6*len(long) || len(saved) < 3*6*len(long) || len(b)+len(saved) > 4<<20 {
		t.Errorf("%d rows of %d bytes, and a question of %d", len(all), len(b), len(saved))
	}
}

func TestWithoutADeskNobodySpeaks(t *testing.T) {
	socket, _ := door(t, time.Minute, uint32(os.Getuid()), nil)
	if a := ask(t, socket, `{"operation":"attention.not_clear","command":"`+id+`","question":{"reply":"r"}}`); len(a.Findings) != 1 {
		t.Errorf("%+v", a)
	}
}
