package replica

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
)

// This test program is also the Litestream that the tests start. It does what the file "does" in its directory says.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "killed" { // PriFly itself, which starts the program and is killed
		sum, _ := digest(os.Args[0])
		if _, err := Start(context.Background(), Setup{Program: os.Args[0], SHA256: sum, Dir: os.Args[2], Log: os.Stderr, Door: http.NotFoundHandler()}); err != nil {
			panic(err)
		}
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	if len(os.Args) < 2 || os.Args[1] != "replicate" && os.Args[1] != "restore" {
		os.Exit(m.Run())
	}
	does := func() string { b, _ := os.ReadFile("does"); return string(b) }
	os.WriteFile("ran", []byte(strings.Join(os.Args[2:], " ")+"\n"+strings.Join(os.Environ(), "\n")), 0o600)
	switch what := does(); {
	case what == "end":
		os.Exit(1)
	case what == "hang":
		time.Sleep(time.Hour)
	case strings.HasPrefix(what, "!"):
		fmt.Fprint(os.Stderr, what[1:])
		os.Exit(1)
	case os.Args[1] == "restore":
		fmt.Print(what)
		return
	}
	if resp, err := http.Get(os.Getenv("PRIFLY_DOOR")); err == nil {
		os.WriteFile("answer", []byte(resp.Status), 0o600)
	}
	l, err := net.Listen("unix", os.Getenv("PRIFLY_SOCKET"))
	if err != nil {
		panic(err)
	}
	panic(http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, _ := io.ReadAll(r.Body)
		os.WriteFile("asked", append([]byte(r.Method+" "+r.URL.Path+" "), asked...), 0o600)
		what := does()
		switch what {
		case "deaf":
			time.Sleep(time.Hour)
		case "die":
			os.Exit(1)
		case "late": // it uploads when the caller has gone, and again when it is told to
			<-r.Context().Done()
			for _, n := range []string{"1", "2"} {
				for os.Remove("upload") != nil {
					time.Sleep(10 * time.Millisecond)
				}
				resp, err := http.Post(os.Getenv("PRIFLY_DOOR"), "", nil)
				if err != nil {
					panic(err)
				}
				os.WriteFile("late"+n, []byte(resp.Status[:3]), 0o600)
			}
			time.Sleep(time.Hour)
		case "half": // of an answer
			io.WriteString(w, `{"txid":7,`)
			w.(http.Flusher).Flush()
			time.Sleep(time.Hour)
		}
		if what[0] != '{' {
			w.WriteHeader(500)
		}
		io.WriteString(w, strings.TrimPrefix(what, "500"))
	})))
}

func setup(t *testing.T) (Setup, func(string)) {
	self, _ := os.Executable()
	sum, err := digest(self)
	dir, err2 := os.MkdirTemp("", "ls") // short, for the socket
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return Setup{Program: self, SHA256: sum, Dir: dir, Database: "/d/factory.db", Bucket: "b", Prefix: "db/1/", Client: "litestream", Secret: "for the door", Log: io.Discard,
		Door: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) })}, func(s string) { os.WriteFile(filepath.Join(dir, "does"), []byte(s), 0o600) }
}

// until waits for what comes in moments, but later on a busy machine.
func until(ok func() bool) bool {
	for range 1500 {
		if ok() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestLitestreamGetsItsSetupAndNothingElse(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "the storage's key")
	s, _ := setup(t)
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	ran, _ := os.ReadFile(filepath.Join(s.Dir, "ran"))
	want := []string{"-config " + s.Dir + "/litestream.yml", "HOME=" + s.Dir, "PRIFLY_SOCKET=" + s.Dir + "/l.sock", "PRIFLY_DATABASE=/d/factory.db", "PRIFLY_BUCKET=b", "PRIFLY_PREFIX=db/1",
		"PRIFLY_DOOR=" + l.at, "LITESTREAM_ACCESS_KEY_ID=litestream", "LITESTREAM_SECRET_ACCESS_KEY=for the door"}
	if string(ran) != strings.Join(want, "\n") {
		t.Errorf("it ran with %s", ran)
	}
	settings, _ := os.ReadFile(filepath.Join(s.Dir, "litestream.yml"))
	if !bytes.Contains(settings, []byte("retention:\n  enabled: false")) || !bytes.Contains(settings, []byte("sign-payload: true")) || !bytes.Contains(settings, []byte("part-size: 256MiB")) || bytes.Contains(settings, []byte("door\"")) {
		t.Errorf("%s", settings)
	}
	if answer, _ := os.ReadFile(filepath.Join(s.Dir, "answer")); string(answer) != "418 I'm a teapot" {
		t.Errorf("the door answered the program %q", answer)
	}
	_, approved := Settings()
	if program, with := l.Digests(); program != s.SHA256 || with != approved {
		t.Errorf("it says that it runs %s with %s", program, with)
	}
	if _, with := (&Litestream{Setup: Setup{Config: "another"}}).Digests(); with == approved {
		t.Error("other settings pass for the approved ones")
	}
	if l.Wait != 100*time.Second {
		t.Errorf("without a limit of the caller's, a start may take %s", l.Wait)
	}
	if host, _, _ := net.SplitHostPort(strings.TrimPrefix(l.at, "http://")); !net.ParseIP(host).IsLoopback() {
		t.Errorf("the door is at %s", l.at)
	}
	if err := l.Stop(); err != nil {
		t.Error(err)
	}
	select {
	case <-l.ended:
	default:
		t.Error("Stop didn't wait for the program's end")
	}
	if _, err := http.Get(l.at); err == nil {
		t.Error("the door is still open")
	}
	os.Remove(filepath.Join(s.Dir, "ran"))
	if _, err := l.Sync(t.Context()); err == nil || !strings.Contains(err.Error(), "was stopped") {
		t.Error("a sync after Stop:", err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "ran")); err == nil {
		t.Error("a sync after Stop started the program")
	}
	if _, err := net.Dial("unix", l.socket()); err == nil {
		t.Error("the program still runs")
	}
	s.SHA256 = Pinned
	if _, err := Start(t.Context(), s); err == nil {
		t.Error("another program was started")
	}
}

// A recovery needs the door, and no program that copies.
func TestOnlyTheDoorIsOpen(t *testing.T) {
	s, _ := setup(t)
	l, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := http.Get(l.at); err != nil || resp.StatusCode != 418 {
		t.Error(resp, err)
	}
	if err := l.Restore(t.Context(), "recovery", 3, s.Dir+"/copy.db"); err != nil {
		t.Error(err)
	}
	if err := l.Stop(); err != nil {
		t.Error(err)
	}
	if _, err := net.Dial("unix", l.socket()); err == nil || l.ended != nil {
		t.Error("it copies")
	}
	if _, err := http.Get(l.at); err == nil {
		t.Error("the door is still open")
	}
}

func TestTheProgramIsComparedAtEveryStart(t *testing.T) {
	s, _ := setup(t)
	self := s.Program
	s.Program = filepath.Join(s.Dir, "litestream")
	if err := os.Symlink(self, s.Program); err != nil {
		t.Fatal(err)
	}
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	l.stop()
	if _, err := l.run(t.Context()); err != nil {
		t.Fatal("the same program didn't start again:", err)
	}
	l.stop()
	os.Remove(s.Program)
	if err := os.WriteFile(s.Program, []byte("#!/bin/sh\ntouch other\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := l.run(t.Context()); err == nil || !strings.Contains(err.Error(), "not the approved "+s.SHA256) {
		t.Error("a changed program:", err)
	}
	if _, err := l.Plan(t.Context(), "plan", 31); err == nil {
		t.Error("a plan from a changed program")
	}
	if err := l.Restore(t.Context(), "reader", 31, s.Dir+"/copy.db"); err == nil {
		t.Error("a restore by a changed program")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "other")); err == nil {
		t.Error("the changed program ran")
	}
}

// check-register-pins.sh compares the same row with the storage probe's pin.
func TestPinnedIsTheRegistersProgram(t *testing.T) {
	register, err := os.ReadFile("../../docs/reference/source-register.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for line := range strings.Lines(string(register)) {
		if strings.HasPrefix(line, "| Litestream (") && strings.Contains(line, "executable SHA-256") {
			if rows++; !strings.Contains(line, "`litestream` executable SHA-256 `"+Pinned+"`") {
				t.Errorf("the register's row names another program than %s: %s", Pinned, line)
			}
		}
	}
	if rows != 1 {
		t.Errorf("the register has %d rows for the program", rows)
	}
}

func TestAProgramThatDoesNotListen(t *testing.T) {
	for _, what := range []string{"end", "hang"} {
		s, does := setup(t)
		does(what)
		if what == "hang" {
			s.Wait = 3 * time.Second // the caller has no limit of its own
		}
		if _, err := Start(t.Context(), s); err == nil || errors.Is(err, context.DeadlineExceeded) != (what == "hang") {
			t.Error(what, err)
		}
		ran, _ := os.ReadFile(filepath.Join(s.Dir, "ran"))
		_, door, _ := strings.Cut(string(ran), "PRIFLY_DOOR=")
		if door, _, _ = strings.Cut(door, "\n"); door == "" {
			t.Error("it never ran")
		} else if _, err := http.Get(door); err == nil {
			t.Error(what, "left the door open")
		}
	}
}

func TestTheProgramEndsWithPriFly(t *testing.T) {
	s, _ := setup(t)
	if out, err := exec.Command(s.Program, "killed", s.Dir).CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("%v: %s", err, out)
	}
	socket := filepath.Join(s.Dir, "l.sock")
	if _, err := os.Stat(socket); err != nil {
		t.Fatal("it never listened:", err)
	}
	if !until(func() bool { _, err := net.Dial("unix", socket); return err != nil }) {
		t.Error("the program outlives PriFly")
	}
}

func TestASyncIsAnExactAnswerOrNone(t *testing.T) {
	s, does := setup(t)
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	for _, c := range []struct {
		does string
		at   uint64
	}{
		{`{"txid":7,"replicated_txid":7}`, 7}, {`{"txid":7,"replicated_txid":8}`, 8}, {`{"txid":7,"replicated_txid":6}`, 0}, {`{"txid":0,"replicated_txid":0}`, 0}, {`{"replicated_txid":7}`, 0},
		{`500{"txid":7,"replicated_txid":7}`, 0}, {`{"txid":7,"replicated_txid":7,"error":"x"}`, 0}, {`{"txid":7,`, 0}, {`{"txid":7,"replicated_txid":7}{`, 0}, {"die", 0}, {`{"txid":9,"replicated_txid":9}`, 9}, // it is started again
	} {
		does(c.does)
		if at, err := l.Sync(t.Context()); at != c.at || (err == nil) != (c.at > 0) {
			t.Errorf("%s: %d, %v", c.does, at, err)
		}
		if c.does == "die" {
			<-l.ended
		}
	}
	if asked, _ := os.ReadFile(filepath.Join(s.Dir, "asked")); string(asked) != `POST /sync {"path":"/d/factory.db","timeout":100,"wait":true}` {
		t.Errorf("it was asked %s", asked)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.Sync(gone); err == nil {
		t.Error("a sync that nobody waits for")
	}
}

func TestAHungProgramIsReplaced(t *testing.T) {
	s, does := setup(t)
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	hangs := func(what string) error { // only a program that hangs has a short limit
		does(what)
		defer func(usual time.Duration) { l.Wait = usual }(l.Wait)
		l.Wait = 300 * time.Millisecond
		_, err := l.Sync(context.WithoutCancel(t.Context())) // the caller has none
		return err
	}
	works := func() {
		t.Helper()
		does(`{"txid":7,"replicated_txid":7}`)
		if at, err := l.Sync(t.Context()); at != 7 {
			t.Fatal(at, err)
		}
	}
	does("die")
	l.Sync(t.Context())
	for range 2 { // the one that is started again hangs at its start
		if err := hangs("hang"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
	works()
	for _, what := range []string{"deaf", "half"} { // it hangs in a sync
		before := l.ended
		if err := hangs(what); err == nil {
			t.Fatal("an answer from a program that hangs")
		}
		works()
		if l.ended == before {
			t.Error(what, "the program that hung still runs")
		}
	}
}

func TestASyncStopsOnlyTheProgramThatItAsked(t *testing.T) {
	s, does := setup(t)
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	does("deaf")
	failed := make(chan error)
	go func() { _, err := l.Sync(t.Context()); failed <- err }()
	if !until(func() bool { _, err := os.Stat(filepath.Join(s.Dir, "asked")); return err == nil }) {
		t.Fatal("it was never asked")
	}
	// Another caller has replaced the program by the time that this one's sync fails.
	l.mu.Lock()
	asked := l.stop
	l.stop = func() { t.Error("it stopped the other caller's program") }
	l.mu.Unlock()
	asked()
	if err := <-failed; err == nil {
		t.Error("an answer from a program that was stopped")
	}
	l.stop = asked
}

// TestAnUploadAfterItsCallerGaveUp: it is charged to the account that is open by then, or refused if none is.
func TestAnUploadAfterItsCallerGaveUp(t *testing.T) {
	s, does := setup(t)
	var meter r2transport.Meter
	account := func(id string) *r2transport.Account {
		room := r2transport.Room{Bytes: 10, Writes: 2, Requests: 2}
		a, err := (&r2transport.Adapter{Name: "a"}).Open(r2transport.Grant{ID: id, Adapter: "a", Class: r2transport.Ordinary, Prefixes: []string{"db/"}, Room: room, Until: time.Now().Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		part, err := a.Reserve(room, 0)
		if err != nil {
			t.Fatal(err)
		}
		return part
	}
	s.Door = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			return
		}
		ended, err := meter.Charge(s.Client, r2transport.Request{Method: "PUT", Key: "db/1/x", Body: []byte("x")})
		if err != nil {
			w.WriteHeader(403)
			return
		}
		ended(r2transport.Record{Status: 200})
	})
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	first, second := account("first"), account("second")
	meter.Use(s.Client, first)
	does("late")
	program := l.ended
	ctx, cancel := context.WithCancel(t.Context())
	go func() { // the caller gives up once the program has been asked
		until(func() bool { _, err := os.Stat(filepath.Join(s.Dir, "asked")); return err == nil })
		cancel()
	}()
	if _, err := l.Sync(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for i, open := range []*r2transport.Account{second, nil} {
		meter.Use(s.Client, open)
		os.WriteFile(filepath.Join(s.Dir, "upload"), nil, 0o600)
		var got []byte
		until(func() bool {
			got, _ = os.ReadFile(filepath.Join(s.Dir, fmt.Sprint("late", i+1)))
			return len(got) == 3
		})
		if want := []string{"200", "403"}[i]; string(got) != want {
			t.Errorf("upload %d got %q, want %s", i+1, got, want)
		}
	}
	if len(first.Ends()) != 0 || len(second.Ends()) != 1 || l.ended != program {
		t.Errorf("the first account paid for %v, the second for %v", first.Ends(), second.Ends())
	}
}

func TestAPlanIsOfTheExactPosition(t *testing.T) {
	s, does := setup(t)
	l := &Litestream{Setup: s, at: "http://door"}
	for _, c := range []struct {
		does  string
		files int
	}{{`{"max_txid":"000000000000001f","files":[{},{},{}]}`, 3}, {`{"max_txid":"000000000000001e","files":[{}]}`, 0}, {`{"max_txid":"000000000000001f","files":[]}`, 0}, {"no plan", 0}, {"end", 0}} {
		does(c.does)
		if n, err := l.Plan(t.Context(), "plan", 31); n != c.files || (err == nil) != (n > 0) {
			t.Errorf("%s: %d, %v", c.does, n, err)
		}
	}
	for _, c := range []struct {
		files string
		at    uint64
		ok    bool
	}{{`{"level":9,"name":"0000000000000001-000000000000001a.ltx"},{"level":0,"name":"000000000000001b-000000000000001f.ltx"}`, 26, true},
		{`{"level":9,"name":"x"}`, 26, false}, {`{"level":1,"name":"0000000000000001-000000000000001f.ltx"}`, 0, true}} {
		does(`{"max_txid":"000000000000001f","files":[` + c.files + `]}`)
		if _, err := l.Plan(t.Context(), "plan", 31); (err == nil) != c.ok || l.Snapshot() != c.at {
			t.Errorf("%s: the snapshot is at %d, %v", c.files, l.Snapshot(), err)
		}
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	does(`{"max_txid":"000000000000001f","files":[{}]}`)
	if n, err := l.Plan(gone, "plan", 31); err == nil {
		t.Error("a plan that nobody waits for:", n)
	}
	if err := l.Restore(gone, "reader", 31, s.Dir+"/copy.db"); err == nil {
		t.Error("a restore that nobody waits for")
	}
	ran, _ := os.ReadFile(filepath.Join(s.Dir, "ran"))
	if !strings.Contains(string(ran), "-dry-run -json -txid 000000000000001f -o "+s.Dir+"/plan.db /d/factory.db\n") || !strings.Contains(string(ran), "ACCESS_KEY_ID=plan\n") {
		t.Errorf("%s", ran)
	}
	does("")
	if err := l.Restore(t.Context(), "reader", 31, s.Dir+"/copy.db"); err != nil {
		t.Error(err)
	}
	ran, _ = os.ReadFile(filepath.Join(s.Dir, "ran"))
	if !strings.Contains(string(ran), " -txid 000000000000001f -o "+s.Dir+"/copy.db /d/factory.db\n") || !strings.Contains(string(ran), "ACCESS_KEY_ID=reader\n") {
		t.Errorf("%s", ran)
	}
	does("end")
	if err := l.Restore(t.Context(), "reader", 31, s.Dir+"/copy.db"); err == nil {
		t.Error("a restore that failed")
	}
}

func TestOnlyALackOfFilesIsAMismatch(t *testing.T) {
	s, does := setup(t)
	l := &Litestream{Setup: s, at: "http://door"}
	does(`{"max_txid":"000000000000001f","files":[{"level":9,"name":"0000000000000001-000000000000001a.ltx"},{"level":0,"name":"000000000000001b-000000000000001f.ltx"}]}`)
	if f, err := l.Files(t.Context(), "plan", 31); err != nil || !slices.Equal(f, []Part{{9, "0000000000000001-000000000000001a.ltx"}, {0, "000000000000001b-000000000000001f.ltx"}}) {
		t.Error(f, err)
	}
	for says, want := range map[string]bool{"!cannot calc restore plan: transaction not available": true, "!connection refused": false} {
		does(says)
		if f, err := l.Files(t.Context(), "plan", 31); f != nil || err == nil || errors.Is(err, ErrMismatch) != want || !strings.Contains(err.Error(), says[1:]) {
			t.Error(says, f, err)
		}
	}
}

func TestAPlansFilesAreReadInFull(t *testing.T) {
	_, s := history(t)
	var files []Part
	for key := range s.files {
		var f Part
		if _, err := fmt.Sscanf(filepath.Base(filepath.Dir(key)), "%04x", &f.Level); err != nil {
			t.Fatal(key, err)
		}
		f.Name = filepath.Base(key)
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b Part) int { return strings.Compare(a.Name, b.Name) })
	var prefix, key string
	for key = range s.files {
		prefix = filepath.Dir(filepath.Dir(key)) + "/"
	}
	key = fmt.Sprintf("%s%04x/%s", prefix, files[1].Level, files[1].Name)
	sound := s.files[key]
	check := func() error { s.read = nil; return Check(t.Context(), s, prefix, files) }
	if err := check(); err != nil || len(s.read) != len(files) {
		t.Fatal(err, s.read)
	}
	changed := slices.Clone(sound)
	changed[39]++ // its time: all of it can be read, and only the checksum is wrong
	if f, err := decode(changed); f == nil || len(f.pages) == 0 || err == nil {
		t.Fatal(f, err)
	}
	for what, b := range map[string][]byte{"missing": nil, "changed": changed, "cut short": sound[:len(sound)/2], "another": s.files[fmt.Sprintf("%s%04x/%s", prefix, files[2].Level, files[2].Name)]} {
		if s.files[key] = b; b == nil {
			delete(s.files, key)
		}
		if err := check(); !errors.Is(err, ErrMismatch) || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v", what, err)
		}
	}
	s.files[key], s.answer = sound, func(string) int { return 403 }
	if err := check(); err == nil || errors.Is(err, ErrMismatch) {
		t.Error("a refused read:", err)
	}
}
