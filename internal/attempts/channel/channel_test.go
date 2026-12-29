package channel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
)

var (
	ctx = context.Background()
	who = attempts.Identity{Attempt: "att_1", Run: "run_1", Generation: 7, Role: "r", Job: "j", Subject: attempts.Subject{ID: "wi_1", Revision: 2, Digest: "d"},
		Manifests: attempts.Manifests{Prompt: "p", Tool: "t", Output: "o"}}
)

// place is a private folder with an attempt's credentials, and its secret.
func place(t *testing.T) (base, file string, secret []byte) {
	t.Helper()
	base = filepath.Join(t.TempDir(), "base")
	s, _ := attempts.Bind(who, time.Now(), attempts.Result)
	file = filepath.Join(base, "att_1", "credentials")
	if err := errors.Join(os.Mkdir(base, 0o700), WriteCredentials(base, "att_1", s, who)); err != nil {
		t.Fatal(err)
	}
	return base, file, s.Bytes()
}

func TestTheCredentialsRepeatTheBinding(t *testing.T) {
	base, file, secret := place(t)
	c, err := ReadCredentials(file)
	if err != nil || c.Identity != who || !bytes.Equal(c.Secret, secret) {
		t.Fatalf("%+v %v", c.Identity, err)
	}
	s, _ := attempts.Bind(who, time.Now())
	if err := WriteCredentials(base, "att_1", s, who); !errors.Is(err, os.ErrExist) {
		t.Errorf("the file is written over: %v", err)
	}
	for _, broken := range []string{"", "{", `{"secret":"","identity":{"attempt":"a"}}`, `{"secret":"YQ==","identity":{}}`, `{"secret":"!hidden","identity":{}}`} {
		f := filepath.Join(t.TempDir(), "f")
		wrote := os.WriteFile(f, []byte(broken), 0o600)
		if _, err := ReadCredentials(f); wrote != nil || err == nil || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%q gives %v", broken, err)
		}
	}
}

// answer listens, reads one request into got, and writes reply.
func answer(t *testing.T, base, reply string, got *Request) string {
	t.Helper()
	l, err := Listen(base, "att_1") // also where an earlier process left its socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		if c, err := l.Accept(); err == nil {
			b, _ := bufio.NewReader(c).ReadBytes('\n')
			_ = json.Unmarshal(b, got)
			_, _ = io.WriteString(c, reply)
			c.Close()
		}
	}()
	return filepath.Join(base, "att_1", "socket")
}

func TestAnAnswerIsWholeOrUnknown(t *testing.T) {
	base, _, secret := place(t)
	message := bytes.Repeat([]byte{'"', 0xff}, attempts.MaxMessageBytes/2) // its exact bytes, whatever they are
	long := strings.Repeat("x", 200<<10)
	for reply, want := range map[string]string{
		`{"outcome":"unresolved","command_id":"cmd_1","published_sequence":0}`: `{"outcome":"unresolved","command_id":"cmd_1","published_sequence":0}`,
		`{"not_known":true}`: `{"not_known":true}`,
		``:                   "", `{"outcome":"rele`: "", `{}`: "", `{"outcome":"released","published_sequence":"x"}`: "", `{"outcome":"released","not_known":true}`: "", `{"outcome":"released","reason":"` + long + `"}`: "",
	} {
		var q Request
		r, err := Ask(ctx, answer(t, base, reply, &q), Request{Secret: secret, Message: message})
		if b, _ := json.Marshal(r); (err != nil) != (want == "") || err == nil && string(b) != want {
			t.Errorf("%.50q gives %s %v", reply, b, err)
		}
		if !bytes.Equal(q.Secret, secret) || !bytes.Equal(q.Message, message) {
			t.Error("the request arrived changed")
		}
	}
}

// Any user can use both from inside, and only this process's user can get inside.
func TestOnlyThisUserGetsInside(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o077))
	base, file, _ := place(t)
	socket := answer(t, base, "", &Request{})
	for path, want := range map[string]os.FileMode{file: 0o444, socket: 0o666, filepath.Dir(socket): 0o755} {
		if i, err := os.Stat(path); err != nil || i.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, i.Mode().Perm(), err, want)
		}
	}
	for _, mode := range []os.FileMode{0o701, 0o710} {
		changed := os.Chmod(base, mode)
		_, socket := Listen(base, "att_1")
		if secret := WriteCredentials(base, "att_2", attempts.Secret{}, who); changed != nil || secret == nil || socket == nil {
			t.Error("others can enter the folder above:", secret, socket)
		}
	}
}

// serves serves the socket of attempt 1. The channel gives what Serve returns.
func serves(t *testing.T, readFor time.Duration, answer func(context.Context, Request) (Response, bool)) (net.Listener, chan error) {
	t.Helper()
	base, _, _ := place(t)
	l, err := Listen(base, "att_1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan error, 1)
	go func() { done <- Serve(l, readFor, time.Minute, answer) }()
	return l, done
}

// Silent, slow and greedy senders get nothing, their connections end, and a right message gets through.
func TestBadConnectionsEnd(t *testing.T) {
	l, _ := serves(t, 20*time.Millisecond, func(_ context.Context, q Request) (Response, bool) { return Response{NotKnown: true}, q.Secret == nil })
	var open []net.Conn
	for n := range 32 {
		c, err := net.Dial("unix", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Minute))
		_, _ = io.WriteString(c, []string{"", `{"secret":`, strings.Repeat(" ", 200<<10), `{"secret":"YQ=="}`}[n%4])
		open = append(open, c)
	}
	for n, c := range open {
		if b, err := io.ReadAll(c); errors.Is(err, os.ErrDeadlineExceeded) || len(b) != 0 {
			t.Errorf("sender %d got %q %v", n%4, b, err)
		}
	}
	for r, begun := (Response{}), time.Now(); !r.NotKnown; r, _ = Ask(ctx, l.Addr().String(), Request{}) { // on a slow machine more than once
		if time.Since(begun) > time.Minute {
			t.Fatal("a right message doesn't get through")
		}
	}
}

// So many are answered at once, and each has its answer before Serve returns.
func TestConnectionsAreAnsweredTogether(t *testing.T) {
	largest := bytes.Repeat([]byte{0xff}, attempts.MaxMessageBytes)
	in, free, answers := make(chan bool, 32), make(chan bool), make(chan error)
	l, done := serves(t, time.Minute, func(c context.Context, q Request) (Response, bool) {
		in <- true
		<-free
		_, limited := c.Deadline()
		return Response{NotKnown: true}, limited && bytes.Equal(q.Message, largest)
	})
	ask := func(c context.Context) {
		_, err := Ask(c, l.Addr().String(), Request{Secret: make([]byte, 32), Message: largest})
		answers <- err
	}
	for range 15 {
		go ask(ctx)
	}
	impatient, leave := context.WithCancel(ctx)
	go ask(impatient)
	for range 16 {
		<-in
	}
	leave()
	if err := <-answers; err == nil {
		t.Error("silence is an answer")
	}
	go ask(ctx)
	time.Sleep(20 * time.Millisecond) // on a slow machine it only hides a fault
	if len(in) != 0 {
		t.Error("too many are answered at once")
	}
	free <- true // one ends, and the next takes its place
	<-in
	free <- true
	l.Close()
	time.Sleep(20 * time.Millisecond) // the same
	if len(done) != 0 {
		t.Error("it returned before the answers")
	}
	close(free)
	for range 16 {
		if err := <-answers; err != nil {
			t.Error(err)
		}
	}
	if err := <-done; !errors.Is(err, net.ErrClosed) {
		t.Error(err)
	}
}
