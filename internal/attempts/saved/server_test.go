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
	during func() // before Accept, and before its answer reaches the server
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

func (k *shaky) Accept(_ context.Context, a string, p, raw []byte, running bool, progress int64) (attempts.Reply, attempts.Reason, error) {
	ctx, leave := k.caller() // out of time while the storage fails
	defer leave()
	k.during()
	r, why, err := k.Keeper.Accept(ctx, a, p, raw, running, progress)
	k.during()
	return r, why, k.or("Accept", err)
}

func (k *shaky) Taken(ctx context.Context, a string) (string, error) {
	command, err := k.Keeper.Taken(ctx, a)
	return command, k.or("Taken", err)
}

func (k *shaky) Status(ctx context.Context, a, c string) (attempts.Reply, bool, error) {
	r, known, err := k.Keeper.Status(ctx, a, c)
	return r, known, k.or("Status", err)
}

// line is a rig that serves attempt 1's socket. One request is sent at a time.
type line struct {
	*rig
	keeper         *shaky
	server         *channel.Server
	stop           func()
	base           string
	delivered, why []string
	looked         int
	unknown        bool // whether the attempt runs
	secret         []byte
	turn           chan bool // full while the server may use all this
}

// serve lets the attempt send every kind but a blocker, and more.
func serve(t *testing.T, more ...attempts.Kind) *line {
	t.Helper()
	r := begin(t)
	secret, b := attempts.Bind(r.db.Who(t, 1), start.Add(time.Hour), append(more, attempts.Progress, attempts.Result, attempts.ContextRequest, attempts.ContractError)...)
	l := &line{rig: r, keeper: &shaky{rig: r, during: func() {}}, base: filepath.Join(t.TempDir(), "base"), secret: secret.Bytes(), stop: func() {}, turn: make(chan bool, 1)}
	_, err := r.Bind(ctx, command(2), "work_item", b)
	if err = errors.Join(err, os.Mkdir(l.base, 0o700), channel.WriteCredentials(l.base, tid("att", 1), secret, r.db.Who(t, 1))); err != nil {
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
	l.server = &channel.Server{Attempt: tid("att", 1), Generation: 7, Keeper: l.keeper, Now: l.Now,
		Running:  func(context.Context) (bool, bool) { l.looked++; return !l.gone, !l.unknown },
		Deliver:  func(m attempts.Message) { l.delivered = append(l.delivered, string(m.Kind)) },
		Rejected: func(r attempts.Reason) { l.why = append(l.why, string(r)) }}
	n, err := channel.Listen(l.base, tid("att", 1))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan bool)
	go func() {
		_ = channel.Serve(n, time.Minute, time.Minute, func(ctx context.Context, q channel.Request) (channel.Response, bool) {
			<-l.turn
			defer func() { l.turn <- true }()
			return l.server.Answer(ctx, q)
		})
		close(done)
	}()
	l.stop = func() { n.Close(); <-done }
}

// ask sends one message with the attempt's secret, and returns the answer.
func (l *line) ask(t *testing.T, raw []byte) string {
	t.Helper()
	return l.as(t, l.secret, raw)
}

func (l *line) as(t *testing.T, secret, raw []byte) string {
	t.Helper()
	return l.request(t, channel.Request{Secret: secret, Message: raw})
}

// about asks for the status of command n.
func (l *line) about(t *testing.T, n int) string {
	t.Helper()
	return l.request(t, channel.Request{Secret: l.secret, Status: tid("cmd", n)})
}

func (l *line) request(t *testing.T, q channel.Request) string {
	t.Helper()
	l.turn <- true
	r, err := channel.Ask(ctx, filepath.Join(l.base, tid("att", 1), "socket"), q)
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
	is(t, l.ask(t, l.stuck(t, 23, "a")), rejected("not_allowed", 23, 2))
	is(t, l.about(t, 23), unknown)
	is(t, l.about(t, 39), unknown)
	is(t, l.about(t, 20), accepted)
	is(t, l.ask(t, request), accepted) // a resend is not delivered again
	is(t, strings.Join(l.delivered, " "), "progress context_request contract_error")
	l.restart(t)
	is(t, l.about(t, 20), unknown)
	is(t, l.ask(t, request), accepted)
	// Nothing says whether the attempt runs, and then that it doesn't.
	l.unknown = true
	is(t, l.ask(t, result), unknown)
	l.unknown, l.gone = false, true
	is(t, l.ask(t, result), rejected("not_running", 10, 2))
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 26, 0)), reject("not_running"))
	is(t, l.about(t, 20), accepted) // also after the attempt has stopped
	l.gone = false
	is(t, strings.Join(l.why, " "), "old_progress not_allowed not_running not_running")
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 26, 0)), accepted) // the refused result closed nothing
	// The storage fails for longer than every limit, and the server restarts meanwhile.
	l.db.Port.Fail.Store(new(context.CancelFunc))
	is(t, l.ask(t, result), unresolved(10, 2))
	l.restart(t)
	is(t, l.ask(t, l.of(t, attempts.Progress, 24, 3)), reject("already_ended"))
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 10, 0)), reject("command_conflict"))
	is(t, l.ask(t, result), unresolved(10, 2))
	is(t, l.about(t, 10), unresolved(10, 2))
	l.works(t)
	is(t, l.about(t, 10), released(10, 3))
	is(t, l.about(t, 19), unknown)
	l.keeper.broken = "Status"
	is(t, l.about(t, 10), unknown)
	for method, want := range map[string]string{"Load": "nothing", "Arrived": unknown, "Accept": unknown} {
		l.keeper.broken = method
		is(t, l.ask(t, result), want)
	}
	l.keeper.broken = "Taken"
	is(t, l.ask(t, result), released(10, 3))
	l.restart(t)
	is(t, l.ask(t, l.of(t, attempts.Progress, 25, 4)), unknown)
	l.keeper.broken = ""
	is(t, l.ask(t, l.of(t, attempts.Progress, 25, 4)), reject("already_ended"))
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 10, 0)), reject("command_conflict"))
}

// While nobody knows whether a result is saved, no other message is accepted.
func TestNothingPassesAResultThatWaits(t *testing.T) {
	l := serve(t)
	l.db.Port.Fail.Store(new(context.CancelFunc))
	l.keeper.during = func() {
		for _, raw := range [][]byte{l.of(t, attempts.ContextRequest, 10, 0), l.of(t, attempts.Progress, 11, 1)} {
			r, _ := l.server.Answer(ctx, channel.Request{Secret: l.secret, Message: raw})
			b, _ := json.Marshal(r)
			l.delivered = append(l.delivered, plain(string(b))) // so that a message that is delivered shows too
		}
	}
	is(t, l.ask(t, l.message(t, 10, `1`)), unresolved(10, 2))
	is(t, strings.Join(l.delivered, " "), strings.Join([]string{unknown, unknown, reject("command_conflict"), reject("already_ended")}, " "))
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
	is(t, l.about(t, 11), unknown)
	is(t, l.about(t, 3), unknown) // another attempt's
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 20, 0)), accepted)
	l.works(t)
	l.now = start.Add(2 * time.Hour)
	is(t, l.about(t, 20), accepted) // also after the secret has expired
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
		if _, err := l.Taken(ctx, tid("att", 1)); l.looked != 0 || l.waiting() != 0 || (err != nil) != (c[0] == "attempt_binding") {
			t.Errorf("looked %d times, and noted %d; a result is taken: %v", l.looked, l.waiting(), err)
		}
	}
}

func TestAnAttemptCanSendSoMany(t *testing.T) {
	l := serve(t)
	is(t, l.about(t, 100), unknown) // a question doesn't count
	for n := range 1000 {
		is(t, l.ask(t, l.of(t, attempts.Progress, 100+n, n+1)), accepted)
	}
	is(t, l.ask(t, l.of(t, attempts.Progress, 99, 1001)), reject("too_many"))
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 97, 0)), reject("too_many"))
	is(t, l.ask(t, l.of(t, attempts.Progress, 100, 1)), accepted) // a resend
	for n := range 100 {
		is(t, l.ask(t, l.of(t, attempts.ContractError, 2000+n, 0)), accepted)
	}
	is(t, l.ask(t, l.of(t, attempts.ContractError, 98, 0)), reject("too_many"))
	is(t, l.ask(t, l.message(t, 10, `1`)), released(10, 3))
	_, b := attempts.Bind(l.db.Who(t, 2), start.Add(time.Hour), attempts.Result)
	if _, err := l.Bind(ctx, command(3), "work_item", b); err != nil {
		t.Fatal(err)
	}
	is(t, l.about(t, 10), released(10, 4)) // the sequence that is published now, not the result's
	if len(l.delivered) != 1100 || len(l.why) != 3 {
		t.Errorf("%d delivered, and why the others weren't: %v", len(l.delivered), l.why)
	}
}

// The socket proves nothing: only the attempt's own secret and values do.
func TestTheSocketTrustsOnlyTheSecret(t *testing.T) {
	l := serve(t)
	raw := l.message(t, 10, `1`)
	other, _ := attempts.Bind(l.db.Who(t, 2), start.Add(time.Hour), attempts.Result)
	is(t, l.as(t, other.Bytes(), raw), refused)
	is(t, l.as(t, nil, raw), refused)
	is(t, l.request(t, channel.Request{Secret: other.Bytes(), Status: tid("cmd", 10)}), refused)
	l.server.Generation = 8
	is(t, l.about(t, 10), refused)
	l.server.Generation = 7
	is(t, l.ask(t, bytes.Replace(raw, []byte(tid("att", 1)), []byte(tid("att", 2)), 1)), refused)
	is(t, l.ask(t, bytes.Replace(raw, []byte(strings.Repeat("3", 64)), []byte(strings.Repeat("5", 64)), 1)), refused)
	s := channel.Server{Attempt: tid("att", 2), Generation: 7, Keeper: l.keeper, Rejected: func(r attempts.Reason) { l.why = append(l.why, string(r)) }}
	if r, ok := s.Answer(ctx, channel.Request{Secret: l.secret, Message: raw}); !ok || r.Reason != attempts.Refused {
		t.Errorf("an attempt without a binding: %+v", r)
	}
	is(t, strings.Join(l.why, " "), "secret secret secret secret attempt manifests.tool binding")
	is(t, l.ask(t, []byte("{")), `{"outcome":"rejected","reason":"malformed"}`)
	is(t, l.ask(t, l.message(t, 10, `"`+strings.Repeat("x", attempts.MaxMessageBytes)+`"`)), `{"outcome":"rejected","reason":"too_large"}`)
	if l.looked != 0 {
		t.Errorf("looked %d times for refused messages", l.looked)
	}
	// One ID for two messages, of which one is not a result.
	is(t, l.ask(t, l.of(t, attempts.ContextRequest, 10, 0)), accepted)
	is(t, l.ask(t, raw), `{"outcome":"rejected","reason":"command_conflict"}`)
}
