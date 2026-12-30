package publication

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// bucket is a storage behind the real transport, grants and uploads.
type bucket struct {
	mu      sync.Mutex
	objects map[string]string
	writes  int
	types   string      // of what was sent
	fails   func() bool // asked at each write
	up      *artifacts.Uploads
	meter   *r2transport.Meter
}

// RoundTrip is the storage's side of a connection.
func (b *bucket) RoundTrip(r *http.Request) (*http.Response, error) {
	w, body := httptest.NewRecorder(), new(strings.Builder)
	_, err := io.Copy(body, r.Body)
	b.mu.Lock()
	defer b.mu.Unlock()
	got, there := b.objects[r.URL.Path]
	if r.Method == "PUT" {
		b.types += r.Header.Get("Content-Type") + " "
		if b.writes++; b.fails() {
			w.WriteHeader(503)
		} else {
			b.objects[r.URL.Path] = body.String()
		}
	} else if !there {
		w.WriteHeader(404)
	}
	w.Body.WriteString(got)
	return w.Result(), err
}

// storing runs a test with a lane and a bucket, under a controlled clock.
func storing(t *testing.T, run func(*testing.T, *line, *bucket)) {
	synctest.Test(t, func(t *testing.T) {
		r, b, via := begin(t, start(t)), &bucket{objects: map[string]string{}, fails: func() bool { return false }, meter: &r2transport.Meter{}}, &http.Transport{}
		defer func() { synctest.Wait(); r.snap.Read((*store.View).Discard) }()
		via.RegisterProtocol("http", b)
		tr := r2transport.New(r2transport.Transport{Storage: &url.URL{Scheme: "http", Host: "r2"}, Bucket: "b", Region: "auto", Clients: map[string]r2transport.Client{"factory": {Prefix: "a/"}},
			Charge: b.meter.Charge, Done: func(r2transport.Record) {}}, via)
		b.up = &artifacts.Uploads{Prefix: "a/", Grants: r2transport.Uploads{Transport: tr, Meter: b.meter, Client: "factory"},
			Named: func(context.Context, string) (bool, error) { return false, nil }, OnHold: func(artifacts.Hold) {}, OnPause: func(string, error, time.Time) {}}
		b.renew(t, "g1")
		run(t, r, b)
	})
}

func (b *bucket) renew(t *testing.T, id string) {
	g, err := (&r2transport.Adapter{Name: "x", Generation: 7}).Open(r2transport.Grant{ID: id, Generation: 7, Adapter: "x", Class: r2transport.Ordinary, Prefixes: []string{"a/"},
		Room: r2transport.Room{Bytes: 1 << 20, Writes: 100, Requests: 100}, Until: time.Now().Add(5 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	b.meter.Use("factory", g)
}

func digest(body string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
}

// packaged decides on a review package that needs these artifacts.
func packaged(n int, bodies ...string) (Decide, map[string]Body) {
	w, held, parts := project(n, int64(n)), map[string]Body{}, []any{}
	from := map[string]any{"id": tid("rpk", n), "revision": 1, "digest": digest("f")}
	for _, b := range bodies {
		held[digest(b)] = Body{"text/plain", []byte(b)}
		parts = append(parts, map[string]any{"source": from, "schema": "s", "artifact": map[string]any{"digest": digest(b), "size": len(b), "media_type": "text/plain", "location": "r2:a/" + digest(b), "access": "factory", "requirement": "REQUIRED", "retention": "recovery root"}})
	}
	w.Records = append(w.Records, map[string]any{"kind": "review_package", "schema_version": 1, "id": tid("pkg", n), "revision": 1, "project": map[string]any{"kind": "project", "id": tid("prj", 1)}, "source": from, "bundle": from,
		"proposed_release": "EXECUTION", "files": parts, "manifest": parts[0].(map[string]any)["artifact"], "evaluations": []any{}, "unsaved": []any{}, "unknown_producer": "u"})
	w.Events = append(w.Events, store.Event{ID: tid("evt", 100+n), Type: "changed", TypeVersion: 1, Subject: store.Ref{Kind: "review_package", ID: tid("pkg", n), Revision: 1}})
	return func(*store.View) (store.Write, error) { return w, nil }, held
}

const nothing = "sequence 0, project 0, 0 events" // is published

func TestACommandsArtifactsGoFirst(t *testing.T) {
	storing(t, func(t *testing.T, r *line, b *bucket) {
		first, held := packaged(1, "one", "two")
		held[digest("two")] = Body{"image/png", []byte("two")}
		b.fails = func() bool { return len(r.lane.turn) != 0 } // the lane is free while it uploads
		for range 2 {                                          // the second time it only answers, and decides nothing
			if a, err := r.lane.SubmitStored(t.Context(), command(1, "project.change", "a"), held, b.up, first); err != nil || a.Disposition != Released || b.types != "image/png text/plain " || len(b.objects) != 2 {
				t.Fatalf("%+v, %v, sent %s", a, err, b.types)
			}
			held, first = nil, func(*store.View) (store.Write, error) { t.Error("asked again"); return store.Write{}, nil }
		}
		second, held := packaged(2, "two", "three")
		delete(held, digest("two")) // it is proved already
		if a, err := r.lane.SubmitStored(t.Context(), command(2, "project.change", "a"), held, b.up, second); err != nil || a.Disposition != Released || b.writes != 3 {
			t.Errorf("%+v, %v, %d writes", a, err, b.writes)
		}
	})
}

func TestOtherContentIsRefused(t *testing.T) {
	storing(t, func(t *testing.T, r *line, b *bucket) {
		for name, change := range map[string]Body{"missing": {}, "without a type": {"", []byte("four")}, "other bytes": {"x", []byte("4our")}, "of another size": {"x", []byte("four")}, "at another place": {"x", []byte("four")}} {
			decide, held := packaged(1, "four", "five")
			held[digest("four")] = change
			if delete(held, map[string]string{"missing": digest("four")}[name]); name == "of another size" {
				w, _ := decide(nil)
				w.Records[len(w.Records)-1]["files"].([]any)[0].(map[string]any)["artifact"].(map[string]any)["size"] = 5
			}
			writes := 0
			if name == "at another place" { // only then something is sent, and its proof doesn't fit
				b.up.Prefix, writes = "a/z/", 1
			}
			_, err := r.lane.SubmitStored(t.Context(), command(1, "project.change", "a"), held, b.up, decide)
			if !errors.Is(err, store.ErrUnproved) || r.shows(t) != nothing || len(r.lane.turn) != 0 || strings.Contains(err.Error(), "handed") != (writes == 0) || (b.writes > 0) && writes == 0 {
				t.Errorf("%s: %v, %d writes", name, err, b.writes)
			}
			b.up.Prefix, b.writes = "a/", 0
		}
	})
}

func TestACallerWhoLeavesAnUpload(t *testing.T) {
	storing(t, func(t *testing.T, r *line, b *bucket) {
		submit := func(wait time.Duration, n int, held map[string]Body, decide Decide, want Disposition, writes int) {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			at := time.Now()
			if a, err := r.lane.SubmitStored(ctx, command(n, "project.change", "a"), held, b.up, decide); err != nil || a.Disposition != want || b.writes != writes || (want == Unresolved) != (time.Since(at) == wait) {
				t.Errorf("%+v, %v, %d writes after %v", a, err, b.writes, time.Since(at))
			}
		}
		b.meter.Use("factory", nil)
		first, held := packaged(1, "one")
		submit(time.Minute, 1, held, first, Unresolved, 0) // it waits for a grant, outside the lane
		if len(r.lane.turn) != 0 {
			t.Error("it holds the lane")
		}
		b.renew(t, "g2")
		submit(time.Minute, 1, held, first, Released, 1)
		r.port.set(func(Group) error { return errors.New("no reply") })
		second, held := packaged(2, "two")
		submit(time.Minute, 2, held, second, Unresolved, 2)
		submit(time.Minute, 2, held, func(*store.View) (store.Write, error) { t.Error("asked again"); return store.Write{}, nil }, Unresolved, 2) // now it waits with the pending group
	})
}

// A decision that hangs ends the command after 2 s, before it is uploaded or saved. It can be sent again.
func TestADecisionThatHangsEndsTheCommand(t *testing.T) {
	storing(t, func(t *testing.T, r *line, b *bucket) {
		yes, held := packaged(1, "one")
		end := make(chan bool)
		defer close(end)
		hangs := func(*store.View) (store.Write, error) { <-end; return store.Write{}, os.ErrPermission }
		r.lane.turn <- struct{}{} // by another command, and nobody waits for that
		for left, after := range map[time.Duration]time.Duration{time.Minute: 2 * time.Second, time.Second: time.Second} {
			ctx, cancel := context.WithTimeout(t.Context(), left)
			defer cancel()
			at := time.Now()
			a, err := r.lane.SubmitStored(ctx, command(1, "project.change", "a"), held, b.up, hangs)
			if errors.Is(err, artifacts.ErrNoDecision) != (left > after) || (a.Disposition == Unresolved) != (left == after) || b.writes != 0 || time.Since(at) != after || r.shows(t) != nothing {
				t.Errorf("a caller who waits %v: %+v, %v after %v, %d writes", left, a, err, time.Since(at), b.writes)
			}
		}
		<-r.lane.turn
		if _, err := r.lane.SubmitStored(t.Context(), command(1, "unknown", "a"), held, b.up, yes); err == nil || b.writes != 0 {
			t.Errorf("of an unknown type: %v, %d writes", err, b.writes)
		}
		if a, err := r.lane.SubmitStored(t.Context(), command(1, "project.change", "a"), held, b.up, yes); err != nil || a.Disposition != Released {
			t.Errorf("sent again: %+v, %v", a, err)
		}
	})
}

// TestARefusedCommandStoresNothing is V03h: the command is decided otherwise after so many writes. The first four fail in
// the last cases, and then it is asked again before the next round.
func TestARefusedCommandStoresNothing(t *testing.T) {
	stale, denied := reject(1, "STALE_REVISION"), func(*store.View) (store.Write, error) { return store.Write{}, os.ErrPermission }
	yes, held := packaged(1, "one", "two")
	other, more := packaged(1, "three")
	held[digest("three")] = more[digest("three")]
	for name, c := range map[string]struct {
		first, then Decide
		after       int // writes
		fail        int
		want        Disposition
		err         error
		writes      int // at the end
	}{
		"stale at first":            {yes, stale, 0, 0, Rejected, nil, 0},
		"stale after one":           {yes, stale, 1, 0, Rejected, nil, 1},
		"stale after both":          {yes, stale, 2, 0, Rejected, nil, 2},
		"denied at first":           {yes, denied, 0, 0, "", os.ErrPermission, 0},
		"denied after one":          {yes, denied, 1, 0, "", os.ErrPermission, 1},
		"denied after both":         {yes, denied, 2, 0, "", os.ErrPermission, 2},
		"stale between two sends":   {yes, stale, 1, 4, Rejected, nil, 1},
		"stale between two rounds":  {yes, stale, 4, 4, Rejected, nil, 4},
		"denied between two rounds": {yes, denied, 4, 4, "", os.ErrPermission, 4},
		"then it needs nothing":     {yes, change(1, 1), 4, 4, Released, nil, 4},
		"then it needs another":     {yes, other, 4, 4, Released, nil, 5},
		"allowed only in the lane":  {stale, yes, -1, 0, "", store.ErrUnproved, 0},
		"denied only in the lane":   {stale, denied, -1, 0, "", os.ErrPermission, 0},
	} {
		storing(t, func(t *testing.T, r *line, b *bucket) {
			b.fails = func() bool { return b.writes <= c.fail }
			a, err := r.lane.SubmitStored(t.Context(), command(1, "project.change", "a"), held, b.up, func(v *store.View) (store.Write, error) {
				b.mu.Lock()
				defer b.mu.Unlock()
				if c.after >= 0 && b.writes < c.after || c.after < 0 && len(r.lane.turn) == 0 {
					return c.first(v)
				}
				return c.then(v)
			})
			shows := map[Disposition]string{"": nothing, Rejected: "sequence 1, project 0, 1 events", Released: r.shows(t)}[c.want]
			if !errors.Is(err, c.err) || a.Disposition != c.want || b.writes != c.writes || r.shows(t) != shows || len(r.lane.turn) != 0 {
				t.Errorf("%s: %+v, %v, %d writes, shows %s", name, a, err, b.writes, r.shows(t))
			}
		})
	}
}

// The same command is saved, published or not, while a second caller uploads for it. Whatever stops that one then, it
// gets the command's answer, or a conflict if it asks for something else.
func TestTheSameCommandTwiceAtOnce(t *testing.T) {
	yes, held := packaged(1, "one")
	other, _ := packaged(1, "two")
	denied := func(*store.View) (store.Write, error) { return store.Write{}, os.ErrPermission }
	for name, then := range map[string]Decide{"stale": reject(1, "STALE_REVISION"), "denied": denied, "denied before it sends again": denied, "without content": other, "at another place": yes} {
		for i, want := range []Disposition{Released, Unresolved, "", ""} {
			storing(t, func(t *testing.T, r *line, b *bucket) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				r.port.set(func(Group) error { return []error{nil, io.EOF, nil, io.EOF}[i] })
				b.up.Prefix = map[bool]string{false: "a/", true: "a/z/"}[name == "at another place"]
				decide, request := yes, "aabb"[i:i+1]
				b.fails = func() bool {
					go r.lane.Submit(ctx, command(1, "project.change", "a"), change(1, 1))
					synctest.Wait()
					decide = then
					return name == "denied before it sends again"
				}
				a, err := r.lane.SubmitStored(ctx, command(1, "project.change", request), held, b.up, func(v *store.View) (store.Write, error) { return decide(v) })
				if a.Disposition != want || errors.Is(err, ErrConflict) != (want == "") || err != nil && want != "" || b.writes != 1 {
					t.Errorf("%s, request %s: %+v, %v, not %q", name, request, a, err, want)
				}
			})
		}
	}
}

func TestOnlyOnePlaceMakesProofs(t *testing.T) {
	out, err := exec.Command("git", "grep", "-lE", `\bProofs\b`, "--", "../../*.go", ":!../../*_test.go").Output()
	if got := strings.Fields(string(out)); err != nil || strings.Join(got, " ") != "../attempts/attempttest/attempttest.go stored.go ../store/artifact.go ../store/write.go" { // the first is only for tests
		t.Errorf("%v: %q", err, got)
	}
}

// cancels is a storage where the owner cancels a command, after a write that reaches the storage limit.
type cancels struct{ *bucket }

func (c cancels) Put(context.Context, string, []byte, func(context.Context) error) (artifacts.Proof, error) {
	c.writes = 1
	return artifacts.Proof{}, &artifacts.Cancelled{Over: func() {}}
}

func TestNothingIsUploadedForWhatTheLimitRefuses(t *testing.T) {
	storing(t, func(t *testing.T, r *line, b *bucket) {
		r.lane.types["test.cancel"] = Type{Control: true}
		decide, held := packaged(1, "one", "two")
		for writes := range 2 { // it may be reached between two uploads
			r.lane.admit = func(context.Context, *store.View) error { return []error{nil, ErrStorageFull}[(b.writes+1)/(writes+1)] }
			if _, err := r.lane.SubmitStored(bg, command(1, "project.change", "a"), held, b.up, decide); !errors.Is(err, ErrStorageFull) || b.writes != writes || r.shows(t) != nothing {
				t.Errorf("%v, %d writes, not %d", err, b.writes, writes)
			}
			b.writes = 0
		}
		if a, err := r.lane.SubmitStored(bg, command(2, "project.change", "b"), held, cancels{b}, decide); err != nil || a.Rejection == nil || a.Rejection.Reason != Cancelled {
			t.Errorf("the rejection of a cancelled command: %+v, %v", a, err)
		}
		if a, err := r.lane.SubmitStored(bg, command(1, "test.cancel", "a"), held, b.up, decide); err != nil || a.Disposition != Released {
			t.Errorf("control work: %+v, %v", a, err)
		}
	})
}
