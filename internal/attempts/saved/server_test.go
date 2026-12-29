package saved

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/query"
)

// shaky is a keeper of which one method fails, by its name.
type shaky struct {
	*rig
	broken string
}

func (k *shaky) or(method string, err error) error {
	if k.broken == method {
		return errors.New("unreadable")
	}
	return err
}

func (k *shaky) Load(ctx context.Context, a string) (attempts.Binding, bool, error) {
	b, found, err := k.Keeper.Load(ctx, a)
	return b, found, k.or("Load", err)
}

func (k *shaky) Arrived(ctx context.Context, a string, p, raw []byte) error {
	return k.or("Arrived", k.Keeper.Arrived(ctx, a, p, raw))
}

func (k *shaky) Accept(_ context.Context, a string, p, raw []byte, running bool) (attempts.Reply, attempts.Reason, error) {
	ctx, leave := k.caller() // out of time while the storage fails
	defer leave()
	r, why, err := k.Keeper.Accept(ctx, a, p, raw, running)
	return r, why, k.or("Accept", err)
}

func (k *shaky) Ended(ctx context.Context, a string) (bool, error) {
	ended, err := k.Keeper.Ended(ctx, a)
	return ended, k.or("Ended", err)
}

// line is a rig that serves attempt 1's socket. One request is sent at a time.
type line struct {
	*rig
	keeper         *shaky
	stop           func()
	base           string
	delivered, why []string
	looked         int
	unknown        bool // whether the attempt runs
	secret         []byte
	turn           chan bool // full while the server may use all this
}

func serve(t *testing.T) *line {
	t.Helper()
	r := begin(t)
	secret, b := attempts.Bind(r.who(t, 1), start.Add(time.Hour), attempts.Progress, attempts.Result, attempts.ContextRequest, attempts.ContractError)
	l := &line{rig: r, keeper: &shaky{rig: r}, base: filepath.Join(t.TempDir(), "base"), secret: secret.Bytes(), stop: func() {}, turn: make(chan bool, 1)}
	_, err := r.Bind(ctx, command(2), "work_item", b)
	if err = errors.Join(err, os.Mkdir(l.base, 0o700)); err != nil {
		t.Fatal(err)
	}
	l.restart(t)
	t.Cleanup(func() { l.stop() })
	return l
}

// restart starts a server that remembers nothing.
func (l *line) restart(t *testing.T) {
	t.Helper()
	l.stop()
	s := &channel.Server{Attempt: tid("att", 1), Generation: 7, Keeper: l.keeper, Now: l.Now,
		Running:  func(context.Context) (bool, bool) { l.looked++; return !l.gone, !l.unknown },
		Deliver:  func(m attempts.Message) { l.delivered = append(l.delivered, string(m.Kind)) },
		Rejected: func(r attempts.Reason) { l.why = append(l.why, string(r)) }}
	n, err := channel.Listen(l.base, tid("att", 1))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan bool)
	answer := func(ctx context.Context, q channel.Request) (channel.Response, bool) {
		<-l.turn
		defer func() { l.turn <- true }()
		return s.Answer(ctx, q)
	}
	go func() { _ = channel.Serve(n, time.Minute, time.Minute, answer); close(done) }()
	l.stop = func() { n.Close(); <-done }
}

// ask sends one message with the attempt's secret, and returns the answer.
func (l *line) ask(t *testing.T, raw []byte) string {
	t.Helper()
	return l.as(t, l.secret, raw)
}

func (l *line) as(t *testing.T, secret, raw []byte) string {
	t.Helper()
	l.turn <- true
	r, err := channel.Ask(ctx, filepath.Join(l.base, tid("att", 1), "socket"), channel.Request{Secret: secret, Message: raw})
	<-l.turn
	if err != nil {
		return "nothing"
	}
	b, _ := json.Marshal(r)
	return plain(string(b))
}

// of is message n of a kind that is not a result. Only progress has a number.
func (l *line) of(t *testing.T, kind attempts.Kind, n, number int) []byte {
	raw := bytes.Replace(progress(l.message(t, n, `1`)), []byte(`"progress","number":1`), fmt.Appendf(nil, `"%s","number":%d`, kind, number), 1)
	return bytes.Replace(raw, []byte(`,"number":0`), nil, 1)
}

const (
	accepted = `{"outcome":"released","provisional":true}`
	unknown  = `{"not_known":true}`
)

func reject(why string) string {
	return `{"outcome":"rejected","reason":"` + why + `","provisional":true}`
}

func TestEachKindHasItsAnswer(t *testing.T) {
	l := serve(t)
	request, result := l.of(t, attempts.ContextRequest, 20, 0), l.message(t, 10, `1`)
	is(t, l.ask(t, l.of(t, attempts.Progress, 19, 2)), accepted)
	is(t, l.ask(t, request), accepted)
	is(t, l.ask(t, l.of(t, attempts.ContractError, 21, 0)), accepted)
	is(t, l.ask(t, l.of(t, attempts.Progress, 22, 1)), reject("old_progress"))
	is(t, l.ask(t, l.of(t, attempts.Blocker, 23, 0)), reject("not_allowed"))
	is(t, l.ask(t, request), accepted) // a resend is not delivered again
	is(t, strings.Join(l.delivered, " "), "progress context_request contract_error")
	l.restart(t)
	is(t, l.ask(t, request), accepted)
	// Nothing says whether the attempt runs, and then that it doesn't.
	l.unknown = true
	is(t, l.ask(t, result), unknown)
	l.unknown, l.gone = false, true
	is(t, l.ask(t, result), rejected("not_running", 10, 2))
	l.gone = false
	is(t, strings.Join(l.why, " "), "old_progress not_allowed not_running")
	// The storage fails for longer than every limit, and the server restarts meanwhile.
	l.port.fail.Store(new(context.CancelFunc))
	is(t, l.ask(t, result), unresolved(10, 2))
	l.restart(t)
	is(t, l.ask(t, result), unresolved(10, 2))
	is(t, l.ask(t, l.of(t, attempts.Progress, 24, 3)), reject("already_ended"))
	l.works(t)
	for method, want := range map[string]string{"Load": "nothing", "Arrived": unknown, "Accept": unknown} {
		l.keeper.broken = method
		is(t, l.ask(t, result), want)
	}
	l.keeper.broken = "Ended"
	is(t, l.ask(t, result), released(10, 3))
	l.restart(t)
	is(t, l.ask(t, l.of(t, attempts.Progress, 25, 4)), unknown)
	l.keeper.broken = ""
	is(t, l.ask(t, l.of(t, attempts.Progress, 25, 4)), reject("already_ended"))
}

// Another attempt's command holds the lane. A result isn't late for that, and closes nothing
// before it is saved.
func TestAResultThatIsNotSavedClosesNothing(t *testing.T) {
	l := serve(t)
	l.hold(t)
	result := l.message(t, 10, `1`)
	l.unknown = true
	is(t, l.ask(t, result), unknown)
	l.unknown = false
	is(t, l.ask(t, l.message(t, 11, `1`)), unknown)
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 20, 0)), accepted)
	l.works(t)
	l.now = start.Add(2 * time.Hour)
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 21, 0)), reject("expired"))
	is(t, l.ask(t, result), released(10, 4))
}

// Whoever has the wrong secret learns only that it was refused, whatever is damaged.
func TestADamagedRecordTellsNobodyMore(t *testing.T) {
	l := serve(t)
	raw := l.message(t, 10, `1`)
	for _, c := range [][3]string{{"worker_attempt", refused, unknown}, {"attempt_binding", "nothing", "nothing"}} {
		l.Published = query.New(l.changed(t, c[0], "UPDATE record_content SET bytes = x'78' WHERE kind = '"+c[0]+"'"))
		is(t, l.as(t, []byte("wrong"), raw), c[1])
		is(t, l.ask(t, raw), c[2])
		if l.looked != 0 || l.waiting() != 0 {
			t.Errorf("looked %d times, and noted %d", l.looked, l.waiting())
		}
	}
}

// The socket proves nothing: only the attempt's own secret and values do.
func TestTheSocketTrustsOnlyTheSecret(t *testing.T) {
	l := serve(t)
	raw := l.message(t, 10, `1`)
	other, _ := attempts.Bind(l.who(t, 2), start.Add(time.Hour), attempts.Result)
	is(t, l.as(t, other.Bytes(), raw), refused)
	is(t, l.as(t, nil, raw), refused)
	is(t, l.ask(t, bytes.Replace(raw, []byte(tid("att", 1)), []byte(tid("att", 2)), 1)), refused)
	is(t, l.ask(t, bytes.Replace(raw, []byte(strings.Repeat("3", 64)), []byte(strings.Repeat("5", 64)), 1)), refused)
	s := channel.Server{Attempt: tid("att", 2), Generation: 7, Keeper: l.keeper, Rejected: func(r attempts.Reason) { l.why = append(l.why, string(r)) }}
	if r, ok := s.Answer(ctx, channel.Request{Secret: l.secret, Message: raw}); !ok || r.Reason != attempts.Refused {
		t.Errorf("an attempt without a binding: %+v", r)
	}
	is(t, strings.Join(l.why, " "), "secret secret attempt manifests.tool binding")
	is(t, l.ask(t, []byte("{")), `{"outcome":"rejected","reason":"malformed"}`)
	if l.looked != 0 {
		t.Errorf("looked %d times for refused messages", l.looked)
	}
	// One ID for two messages, of which one is not a result.
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 10, 0)), accepted)
	is(t, l.ask(t, raw), `{"outcome":"rejected","reason":"command_conflict"}`)
}
