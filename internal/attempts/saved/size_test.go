package saved

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/store"
)

// sizing is a progress message with a size statement about Work Item 1.
func (r *rig) sizing(t *testing.T, n, number, lines int) []byte {
	body := fmt.Sprintf(`{"schema_version": 1, "size_statement": {"work_item": "%s", "net_lines": %d, "files": 3, "read": ["internal/a.go", "docs/b.md"]}}`, tid("wi", 1), lines)
	return bytes.Replace(progress(r.message(t, n, body)), []byte(`"number":1`), fmt.Appendf(nil, `"number":%d`, number), 1)
}

// sizes is what is published of an item's statements.
func (r *rig) sizes(t *testing.T, item int) (s string) {
	t.Helper()
	if err := r.Published.Read(func(v *store.View) error {
		events, err := v.Events(ctx, 0, 100)
		for _, e := range events {
			var of struct{ Subject ref }
			var one Statement
			if err = errors.Join(err, json.Unmarshal(e, &of)); of.Subject.Kind != "attempt_report" {
				continue
			}
			b, _, e := v.Record(ctx, of.Subject.ID)
			if err = errors.Join(err, whole(b, e, &one)); one.WorkItem.ID != tid("wi", item) {
				continue
			}
			if raw, e := v.Body(ctx, one.Message.Digest); e != nil || len(raw) != one.Message.Size {
				t.Errorf("its message is missing: %v", e)
			}
			s += fmt.Sprintf("%s: %d lines, %d files, read %v; ", one.Attempt.ID[len(one.Attempt.ID)-1:], one.Size.NetLines, one.Size.Files, one.Size.Read)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

const (
	small = "1: 200 lines, 3 files, read [internal/a.go docs/b.md]; "
	big   = "1: 300 lines, 3 files, read [internal/a.go docs/b.md]; "
)

// reported is the answer to a statement that is published.
func reported(cmd, seq int) string {
	return fmt.Sprintf(`{"outcome":"released","command_id":"cmd%d","changed":{"kind":"attempt_report","id":"atb","revision":1},"published_sequence":%d,"generation":7}`, cmd, seq)
}

func TestAStatementIsSavedFirst(t *testing.T) {
	l := serve(t)
	raw := l.sizing(t, 10, 2, 200)
	l.db.Port.Fail.Store(new(context.CancelFunc))
	is(t, l.ask(t, raw), unresolved(10, 2))
	is(t, l.sizes(t, 1), "")
	is(t, l.ask(t, l.of(t, attempts.Progress, 11, 2)), reject("old_progress"))
	is(t, l.ask(t, l.of(t, attempts.Progress, 11, 3)), accepted) // other progress goes on, and waits for nothing
	l.works(t)
	is(t, l.ask(t, raw), reported(10, 3)) // though its number is old
	is(t, l.sizes(t, 1), small)
	if err := l.Published.Read(func(v *store.View) error {
		c, _, err := v.Record(ctx, tid("cmd", 10))
		if !bytes.Contains(c, []byte(`"command_type":"`+SizeType+`"`)) { // so it publishes alone
			t.Errorf("another type of command saved it: %s", c)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	is(t, strings.Join(l.delivered, " "), "progress")
	is(t, l.ask(t, l.sizing(t, 12, 3, 300)), rejected("old_progress", 12, 3))
	is(t, l.ask(t, l.sizing(t, 12, 4, 300)), reported(12, 4)) // the Worker has learnt more
	is(t, l.sizes(t, 1), small+big)
	is(t, l.ask(t, l.of(t, attempts.Progress, 13, 4)), reject("old_progress"))
	is(t, l.ask(t, l.sizing(t, 11, 5, 1)), `{"outcome":"rejected","reason":"command_conflict"}`)
	first := l.ask(t, raw)
	l.restart(t)
	is(t, l.ask(t, l.of(t, attempts.Progress, 14, 1)), accepted) // a restart forgets the numbers
	is(t, l.ask(t, raw), first)
	is(t, l.sizes(t, 1), small+big)
	for _, other := range [][]byte{l.sizing(t, 10, 2, 201), l.message(t, 10, `1`)} {
		if got := l.ask(t, other); !strings.Contains(got, `"rejected","reason":"command_conflict"`) {
			t.Errorf("other bytes under its ID: %s", got)
		}
	}
	// The result closes it, and a statement still has its answer.
	is(t, l.ask(t, l.message(t, 15, `1`)), released(15, 5))
	is(t, l.ask(t, l.sizing(t, 16, 20, 1)), rejected("already_ended", 16, 5))
	is(t, l.ask(t, raw), strings.Replace(first, `sequence":4`, `sequence":5`, 1))
}

func TestWhichStatementsAreRefused(t *testing.T) {
	l := serve(t)
	raw := l.sizing(t, 10, 1, 200)
	malformed := `{"outcome":"rejected","reason":"malformed"}`
	is(t, l.ask(t, bytes.Replace(raw, []byte(`"files":3`), []byte(`"files":-3`), 1)), malformed)
	is(t, l.ask(t, bytes.Replace(raw, []byte(tid("wi", 1)+`","net`), []byte(tid("wi", 2)+`","net`), 1)), rejected("malformed", 10, 2)) // another item
	reply, why, err := l.Accept(ctx, tid("att", 1), l.secret, bytes.Replace(raw, []byte(`"files":3`), []byte(`"files":-3`), 1), true, 0)
	if err != nil || why != "size_statement" || reply.Reason != attempts.Malformed {
		t.Errorf("%+v %q %v", reply, why, err)
	}
	is(t, l.as(t, []byte("wrong"), raw), refused)
	l.gone = true
	is(t, l.ask(t, raw), rejected("not_running", 10, 2))
	l.gone = false
	l.now = start.Add(time.Hour)
	is(t, l.ask(t, raw), rejected("expired", 10, 2))
	l.now = start
	is(t, l.sizes(t, 1)+l.sizes(t, 2), "")
	is(t, l.ask(t, raw), reported(10, 3)) // a refusal is not remembered
	is(t, strings.Join(l.why, " "), "size_statement malformed secret not_running expired")
}

// A Reviewer says how large a change is that exists, not what an attempt expects.
func TestOnlyAnImplementerStatesASize(t *testing.T) {
	r := begin(t)
	who := r.db.Who(t, 1)
	who.Role = "reviewer"
	secret, b := attempts.Bind(who, start.Add(time.Hour), attempts.Progress)
	if _, err := r.Bind(ctx, command(2), "work_item", b); err != nil {
		t.Fatal(err)
	}
	raw := bytes.Replace(r.sizing(t, 10, 1, 200), []byte(`"implementer"`), []byte(`"reviewer"`), 1)
	is(t, r.send(t, secret.Bytes(), raw), rejected("not_allowed", 10, 2))
	raw = bytes.Replace(raw, []byte(`"work_item":"`+tid("wi", 1)), []byte(`"work_item":"`+tid("wi", 2)), 1)
	is(t, r.send(t, secret.Bytes(), raw), rejected("not_allowed", 10, 2)) // whatever item it names
	is(t, r.sizes(t, 1), "")
}

// While another attempt's command holds the lane, nothing says that the statement is saved.
func TestAStatementThatCantBeSavedIsNotKnown(t *testing.T) {
	l := serve(t)
	l.hold(t)
	raw := l.sizing(t, 10, 1, 200)
	is(t, l.ask(t, raw), unknown)
	l.works(t)
	l.now = start.Add(time.Hour)
	is(t, l.ask(t, raw), rejected("expired", 10, 3)) // only a result is judged by when it first came
	l.now = start
	is(t, l.ask(t, raw), reported(10, 4))
}
