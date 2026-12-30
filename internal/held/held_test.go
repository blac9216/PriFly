package held

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx context.Context // of the running test

var away context.CancelFunc = func() {} // makes the storage fail

func digest(body string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(body))) }

// world is a storage that answers each send of a file with status, and a published state.
type world struct {
	*Keeper
	waits    *artifacts.Waits
	db       *attempttest.DB
	sending  sync.Mutex
	status   map[string]int // by digest. 0 is 200
	objects  map[string][]byte
	sends    map[string]int
	named    bool
	blind    error            // published state can't be read
	during   []artifacts.Wait // the waiting commands at the last send
	failed   []error          // of holds that were not saved
	stop     func()
	commands int
}

func (w *world) Reserve(context.Context, int64, int, int) (artifacts.Reservation, error) {
	return w, nil
}
func (w *world) Release()                              {}
func (w *world) Place(context.Context) (func(), error) { return func() {}, nil }
func (w *world) Send(_ context.Context, q storage.Request) (storage.Answer, error) {
	digest := strings.TrimPrefix(q.Key, "a/")
	w.sending.Lock()
	defer w.sending.Unlock()
	switch {
	case !q.Create && w.objects[digest] != nil:
		return storage.Answer{Status: 200, Body: w.objects[digest]}, nil
	case !q.Create:
		return storage.Answer{Status: 404}, nil
	}
	w.sends[digest]++
	w.during = w.waits.Waiting()
	if w.status[digest] != 0 {
		return storage.Answer{Status: w.status[digest]}, nil
	} else if w.objects[digest] != nil {
		return storage.Answer{Status: 412}, nil
	}
	w.objects[digest] = q.Body
	return storage.Answer{Status: 200}, nil
}

// in runs test under a controlled clock.
func in(t *testing.T, test func(t *testing.T, w *world)) {
	synctest.Test(t, func(t *testing.T) {
		ctx = t.Context()
		dir := t.TempDir()
		path := filepath.Join(dir, "factory.db")
		err := store.Create(ctx, path, attempttest.ID("fac", 1), "v-test", time.Now)
		db, unopened := store.Open(ctx, path)
		if err = errors.Join(err, unopened, db.Copy(ctx, filepath.Join(dir, "seed")), db.Close()); err != nil {
			t.Fatal(err)
		}
		w := &world{db: attempttest.Open(t, dir, "seed", types()), status: map[string]int{}, objects: map[string][]byte{}, sends: map[string]int{}}
		t.Cleanup(func() { w.stop() })
		w.start(t)
		test(t, w)
	})
}

// types has a command that stores a file, and one that can't.
func types() map[string]publication.Type {
	types := attention.Types()
	types["test.keep"], types["test.forget"] = publication.Type{}, publication.Type{ForgetsRejections: true}
	return types
}

// start starts PriFly on what is saved and what is published.
func (w *world) start(t *testing.T) {
	t.Helper()
	w.Keeper = &Keeper{Desk: &attention.Desk{Lane: w.db.Lane, Now: time.Now}, Published: w.db.Published, Actor: attempttest.ID("act", 9)}
	w.Uploads = &artifacts.Uploads{Prefix: "a/", Grants: w, OnHold: w.OnHold, Named: func(context.Context, string) (bool, error) { return w.named, w.blind }}
	w.waits = artifacts.Watch(w.Uploads)
	w.Waits = w.waits
	if _, _, holds := w.db.Lane.Pending(); holds {
		if err := w.Resume(ctx); err != ErrPending {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.db.Lane.Retry(ctx), w.Resume(ctx)); err != nil {
		t.Fatal(err)
	}
	running, stop := context.WithCancel(ctx)
	go w.Run(running, func(err error) { w.failed = append(w.failed, err) })
	w.stop = func() { stop(); synctest.Wait(); w.db.Published.Read((*store.View).Discard) }
}

// published copies what is saved, which is published as well, for the next start.
func (w *world) published(t *testing.T) {
	t.Helper()
	if err := w.db.Store.Copy(ctx, filepath.Join(w.db.Dir, "published")); err != nil {
		t.Fatal(err)
	}
}

func (w *world) restart(t *testing.T) {
	t.Helper()
	w.stop()
	w.db.Store.Close()
	w.db = attempttest.Open(t, w.db.Dir, "published", types())
	w.start(t)
}

// put uploads body for a command, and says how it ended.
func (w *world) put(ctx context.Context, command int, body string) <-chan error {
	done := make(chan error, 1)
	up := artifacts.Of{Waits: w.waits, Command: attempttest.ID("cmd", command)}
	go func() {
		p, err := up.Put(ctx, "text/plain", []byte(body), func(context.Context) error { return nil })
		if err == nil && p.Digest != digest(body) {
			err = errors.New("another file's proof")
		}
		done <- err
	}()
	synctest.Wait()
	return done
}

// items are the open items, by what PriFly says happened.
func (w *world) items(t *testing.T) (out []attention.Item) {
	t.Helper()
	if err := w.db.Published.Read(func(v *store.View) error {
		for _, body := range []string{"x", "y", "z"} {
			i, err := attention.Open(v.Attention(ctx, condition+digest(body)))
			if err == nil {
				out = append(out, i)
			} else if !errors.Is(err, attention.ErrNoItem) {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *world) allow(ctx context.Context, i attention.Item, revision int64) (publication.Answer, error) {
	w.commands++
	return w.Allow(ctx, store.Command{ID: attempttest.ID("cmd", 500+w.commands), Actor: attempttest.ID("act", 1), Correlation: "test", Target: &store.Ref{Kind: "attention_item", ID: i.ID, Revision: revision}})
}

// unclear lets every commit fail without taking effect: the row that it adds refers to nothing.
const unclear = "CREATE TRIGGER unclear AFTER INSERT ON application_transaction BEGIN INSERT INTO project VALUES ('prj_x', 1); END"

func (w *world) exec(t *testing.T, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.db.Dir, "factory.db"))
	if err == nil {
		_, err = db.Exec(statement)
	}
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

// offered is what the owner reads about the options.
func offered(i attention.Item) string {
	var b strings.Builder
	for n, o := range i.Parts["options"].Offered {
		c := i.Parts["cost"].Options[n]
		fmt.Fprintln(&b, o.Option, "|", o.Consequence, "|", c.Option, "|", c.Cost, "|", c.Undo)
	}
	best := i.Parts["options"].Recommendation
	return b.String() + best.Option + ": " + best.Reason
}

func ended(done <-chan error) string {
	synctest.Wait()
	select {
	case err := <-done:
		return fmt.Sprint(err)
	default:
		return "waits"
	}
}

func TestTheOwnerHearsOfAHoldAndEndsIt(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		x := digest("x")
		w.status[x] = 503
		one, two := w.put(ctx, 1, "x"), w.put(ctx, 2, "x")
		if got := ended(w.put(ctx, 3, "y")); got != "<nil>" {
			t.Fatal("another file:", got)
		}
		time.Sleep(10 * time.Second)
		if got := w.waits.Waiting(); len(got) != 2 || got[0].Command != attempttest.ID("cmd", 1) || got[1].Command != attempttest.ID("cmd", 2) || got[0].Digest != x || time.Until(got[0].Until) <= 0 || !strings.Contains(got[0].Why, "503") {
			t.Fatalf("%+v", got)
		}
		if len(w.items(t)) != 0 {
			t.Fatal("the owner was asked about a pause")
		}
		time.Sleep(3 * time.Hour)
		items := w.items(t)
		if len(items) != 1 || w.sends[x] != 16 {
			t.Fatalf("after %d sends: %+v", w.sends[x], items)
		}
		i := items[0]
		if facts := i.Parts["what_happened"].Facts; !strings.Contains(facts, "file "+x+" 16 times") || !strings.Contains(facts, "503") || strings.Contains(facts, "damaged") ||
			len(i.Missing()) != 0 || i.Answer != "NEEDED" || i.Urgency != "ACTION_REQUIRED" || i.Parts["options"].Recommendation.Option != "Allow another try" {
			t.Errorf("%+v", i)
		}
		if got := offered(i); got != `Allow another try | PriFly tries again, up to 16 times. If that fails, it asks again. | Allow another try | Up to 16 times the file's size in uploads. | No, but nothing is overwritten.
Leave it held | The commands that need the file keep waiting. | Leave it held | Nothing. | Yes. You can allow it later.
Allow another try: It helps once the storage works and accepts PriFly's key.` || !strings.Contains(i.Parts["background"].Text, "stops at once after an answer that is final") {
			t.Error(got)
		}
		if got := w.waits.Waiting(); len(got) != 2 || !got[0].Until.IsZero() {
			t.Errorf("%+v", got)
		}
		if _, err := w.allow(ctx, i, 9); !errors.Is(err, attention.ErrStale) || ended(one) != "waits" {
			t.Error("another revision:", err)
		}
		if time.Sleep(3 * time.Hour); w.sends[x] != 16 || len(w.items(t)) != 1 {
			t.Fatal("a refused answer changed something:", w.sends, w.items(t))
		}
		// Another total that fails as well is a new question.
		if a, err := w.allow(ctx, i, 1); err != nil || a.Disposition != publication.Released || len(w.items(t)) != 0 {
			t.Fatal(a, err)
		}
		time.Sleep(3 * time.Hour)
		items = w.items(t)
		if len(items) != 1 || items[0].ID == i.ID || w.sends[x] != 32 {
			t.Fatalf("after %d sends: %+v", w.sends[x], items)
		}
		w.status[x] = 0
		if _, err := w.allow(ctx, items[0], 1); err != nil || ended(one) != "<nil>" || ended(two) != "<nil>" || len(w.items(t)) != 0 || len(w.waits.Waiting()) != 0 || len(w.during) != 0 {
			t.Error(err, w.waits.Waiting())
		}
		if _, err := w.allow(ctx, items[0], 2); !errors.Is(err, attention.ErrNoItem) {
			t.Error("allowed twice:", err)
		}
	})
}

func TestARestartKeepsASavedHold(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		x, y, z := digest("x"), digest("y"), digest("z")
		w.status[x], w.status[y], w.status[z] = 403, 403, 403
		before, end := context.WithCancel(ctx)
		one := w.put(before, 1, "x")
		if len(w.items(t)) != 1 || w.sends[x] != 1 {
			t.Fatal(w.sends, w.items(t))
		}
		w.published(t)
		w.db.Port.Fail.Store(&away) // so the second hold is saved, and not published
		two := w.put(before, 2, "y")
		w.db.Store.Close() // and the third isn't even saved
		three := w.put(before, 3, "z")
		if got := w.waits.Waiting(); len(got) != 3 || len(w.items(t)) != 1 {
			t.Fatalf("%+v", got)
		}
		if end(); ended(one) == "waits" || ended(two) == "waits" || ended(three) == "waits" || len(w.waits.Waiting()) != 0 {
			t.Fatal("a command that ended still waits")
		}
		clear(w.status)
		w.restart(t)
		if got := ended(w.put(ctx, 3, "z")); got != "<nil>" {
			t.Error("a hold that nobody saved stands:", got)
		}
		again := []<-chan error{w.put(ctx, 1, "x"), w.put(ctx, 2, "y")}
		got, items := w.waits.Waiting(), w.items(t)
		if len(got) != 2 || !got[0].Until.IsZero() || !strings.Contains(got[0].Why, x) || len(items) != 2 || w.sends[x] != 1 || w.sends[y] != 1 {
			t.Fatalf("%+v after %v", got, w.sends)
		}
		for n, i := range items {
			if _, err := w.allow(ctx, i, 1); err != nil || ended(again[n]) != "<nil>" {
				t.Error(n, err)
			}
		}
		unread, stop := context.WithCancel(ctx)
		if stop(); w.Resume(unread) == nil {
			t.Error("holds that can't be read are none")
		}
		w.published(t)
		w.restart(t)
		if len(w.items(t)) != 0 || ended(w.put(ctx, 1, "x")) != "<nil>" {
			t.Error("an ended hold stands again")
		}
	})
}

func TestTheOwnersTimeEndsFirst(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		x := digest("x")
		w.status[x] = 403
		one := w.put(ctx, 1, "x")
		i := w.items(t)[0]
		// The owner's answer is saved, and its caller doesn't wait for the publication.
		w.db.Port.Fail.Store(&away)
		short, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if a, err := w.allow(short, i, 1); err != nil || a.Disposition != publication.Unresolved || a.Command != attempttest.ID("cmd", 500+w.commands) || ended(one) != "waits" || len(w.items(t)) != 1 {
			t.Fatal(a, err)
		}
		// Asked again meanwhile, it frees the file once: this one is held again at once.
		w.commands--
		twice := make(chan error, 1)
		go func() { _, err := w.allow(ctx, i, 1); twice <- err }()
		synctest.Wait()
		w.db.Port.Fail.Store(nil)
		if err := w.Desk.Lane.Retry(ctx); err != nil || ended(twice) != "<nil>" || ended(one) != "waits" || w.sends[x] != 2 || len(w.items(t)) != 1 || w.items(t)[0].ID == i.ID {
			t.Error(err, w.sends, w.items(t))
		}
	})
}

func TestOtherContentUnderAName(t *testing.T) {
	for want, c := range map[string]struct {
		named bool
		blind error
	}{
		"no saved evidence is damaged": {}, "evidence that PriFly needs is damaged": {named: true}, "It is not known if saved evidence is damaged: no answer": {blind: errors.New("no answer")},
	} {
		in(t, func(t *testing.T, w *world) {
			w.objects[digest("x")], w.named, w.blind = []byte("other"), c.named, c.blind
			w.put(ctx, 1, "x")
			items := w.items(t)
			if len(items) != 1 {
				t.Fatal(want, items)
			}
			if p := items[0].Parts; !strings.Contains(p["what_happened"].Facts, want) || !strings.Contains(p["what_happened"].Facts, digest("x")) || p["options"].Recommendation.Option != "Leave it held" || len(items[0].Missing()) != 0 {
				t.Errorf("%s: %+v", want, p)
			}
			if got := offered(items[0]); got != `Leave it held | The commands that need the file keep waiting while you look at the storage. | Leave it held | Nothing. | Yes. You can allow it later.
Allow another try | PriFly tries again. If the other content is still there, it asks again. | Allow another try | Up to 16 times the file's size in uploads. | No, but nothing is overwritten.
Leave it held: Another try finds the same content until you have removed it.` || !strings.Contains(items[0].Parts["what_happened"].Facts, "The cause: create a/"+digest("x")+": "+storage.ErrOtherBytes.Error()) {
				t.Error(got, items[0].Parts["what_happened"])
			}
		})
	}
}

// Only a hold of Factory's own can be allowed, and only that is held again.
func TestAnotherItemIsNoHold(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		p := attention.Problem{Condition: "slow", Scope: []attention.Ref{{Kind: "actor", ID: w.Actor}}, Urgency: "INFORMATIONAL", NextAction: "Look.", Answer: "NEEDED"}
		for n, name := range []string{"factory_check", "worker_result"} {
			if n == 1 {
				p.Condition = condition + digest("y")
			}
			a, err := w.Desk.Raise(ctx, store.Command{ID: attempttest.ID("cmd", 900+n), Actor: attempttest.ID("act", 9), Correlation: "test"}, name, map[string]string{"found": "f", "words": "w"}, nil, p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.allow(ctx, attention.Item{ID: a.Changed[0].ID}, 1); !errors.Is(err, attention.ErrNoItem) {
				t.Error(name, err)
			}
		}
		w.published(t)
		w.restart(t)
		if got := ended(w.put(ctx, 1, "y")); got != "<nil>" {
			t.Error(got)
		}
	})
}

// A commit that had no effect ends no hold and tells nobody. It is made again, and the upload goes on only after that.
func TestAnUnclearCommit(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		x := digest("x")
		w.status[x] = 403
		w.exec(t, unclear)
		w.Desk.Now = func() time.Time { // the second hold comes while the first is told
			w.Desk.Now = time.Now
			w.OnHold(artifacts.Hold{Digest: digest("y"), Why: storage.ErrFinal})
			return time.Now()
		}
		one := w.put(ctx, 1, "x")
		w.exec(t, "DROP TRIGGER unclear")
		time.Sleep(29 * time.Second)
		if len(w.items(t)) != 0 {
			t.Fatal("told by a commit that had no effect, or too soon", w.items(t))
		}
		time.Sleep(2 * time.Second)
		if len(w.items(t)) != 2 {
			t.Fatal("not both are told", w.items(t))
		}
		i := w.items(t)[0]
		w.status[x] = 0
		w.exec(t, unclear)
		short, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if a, err := w.allow(short, i, 1); err != nil || a.Disposition != publication.Unresolved || ended(one) != "waits" || w.sends[x] != 1 {
			t.Fatal("goes on while its hold is published:", a, err, w.sends)
		}
		if time.Sleep(3 * again); ended(one) != "waits" || w.sends[x] != 1 || len(w.items(t)) != 2 {
			t.Fatal("goes on after several commits that had no effect:", w.sends)
		}
		w.exec(t, "DROP TRIGGER unclear")
		time.Sleep(again)
		if ended(one) != "<nil>" || w.sends[x] != 2 || len(w.items(t)) != 1 {
			t.Fatal("not made again:", w.sends)
		}
		// Whoever didn't hear that asks again under the same ID.
		w.commands--
		if a, err := w.allow(ctx, i, 1); err != nil || a.Disposition != publication.Released {
			t.Error(a, err)
		}
		w.commands--
		if _, err := w.allow(ctx, i, 2); !errors.Is(err, publication.ErrConflict) {
			t.Error("another request under the same ID:", err)
		}
		if w.sends[x] != 2 {
			t.Error(w.sends)
		}
	})
}

// Every hold counts after a restart, however many open items there are.
func TestManyHolds(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		bodies := []string{}
		for n := range 101 {
			body := fmt.Sprint("file ", n)
			w.status[digest(body)] = 403
			bodies = append(bodies, body)
			w.put(ctx, n, body)
		}
		clear(w.status)
		w.published(t)
		w.restart(t)
		for n, body := range bodies {
			if ended(w.put(ctx, n, body)) != "waits" {
				t.Fatal("a hold is lost")
			}
		}
		if ended(w.put(ctx, 200, "y")) != "<nil>" {
			t.Error("another file waits")
		}
	})
}

// Two holds wait while the database is closed. Both are told once it is open again.
func TestAClosedDatabase(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		if err := errors.Join(w.db.Store.Copy(ctx, filepath.Join(w.db.Dir, "again")), w.db.Published.Read((*store.View).Discard), w.db.Store.Close()); err != nil {
			t.Fatal(err)
		}
		w.OnHold(artifacts.Hold{Digest: digest("x"), Why: storage.ErrFinal, Sends: 1})
		time.Sleep(10 * time.Second)
		w.OnHold(artifacts.Hold{Digest: digest("y"), Why: storage.ErrFinal, Sends: 1})
		time.Sleep(30 * time.Second) // both were tried together once
		w.mu.Lock()                  // which Run takes before it reads them
		w.db = attempttest.Open(t, w.db.Dir, "again", attention.Types())
		w.Desk.Lane = w.db.Lane
		w.mu.Unlock()
		synctest.Wait()
		if got := w.items(t); len(got) != 0 || len(w.failed) != 3 { // one try of the first, then one of each
			t.Fatal("told in a closed database, or not every try is reported", got, w.failed)
		}
		time.Sleep(25 * time.Second)
		if got := w.items(t); len(got) != 2 {
			t.Fatal("not both are told", got)
		}
	})
}

// The owner cancels one of two commands that wait for the same held file: only that one ends, for good.
func TestAWaitingCommandIsCancelled(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		x := digest("x")
		w.status[x] = 403
		stored := func(ctx context.Context, n int, kind string) (publication.Answer, error) {
			id := attempttest.ID("cmd", n)
			return w.Desk.Lane.SubmitStored(ctx, store.Command{ID: id, Type: kind, TypeVersion: 1, RequestDigest: x, Actor: attempttest.ID("act", 1), Correlation: id}, map[string]publication.Body{x: {MediaType: "text/plain", Bytes: []byte("x")}},
				artifacts.Of{Waits: w.waits, Command: id}, func(*store.View) (store.Write, error) {
					return store.Write{Records: []map[string]any{{"digest": x, "size": 1, "media_type": "text/plain", "location": "r2:a/" + x, "requirement": "REQUIRED"}}}, nil
				})
		}
		if _, err := stored(ctx, 100, "test.forget"); err == nil || !strings.Contains(err.Error(), "rejections aren't kept") || w.sends[x] != 0 {
			t.Fatal("its rejection would be lost:", err, w.sends)
		}
		keep := func(ctx context.Context, n int) <-chan publication.Answer {
			done := make(chan publication.Answer, 1)
			go func() {
				a, err := stored(ctx, n, "test.keep")
				if err != nil {
					t.Error(n, err)
				}
				done <- a
			}()
			synctest.Wait()
			return done
		}
		one, two := keep(ctx, 101), keep(ctx, 102)
		if len(w.waits.Waiting()) != 2 {
			t.Fatal(w.waits.Waiting())
		}
		for _, id := range []string{attempttest.ID("cmd", 103), w.items(t)[0].ID} {
			if _, err := w.Cancel(ctx, id); err != ErrNotWaiting {
				t.Error(id, err)
			}
		}
		w.db.Port.Fail.Store(&away)
		asks := func(n int) string {
			short, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			a, err := w.Cancel(short, attempttest.ID("cmd", n))
			return fmt.Sprint(a.Disposition, err)
		}
		const open, never = "OUTCOME_UNRESOLVED<nil>", "no command with this ID waits for a file to be stored"
		if got := []string{asks(101), asks(101), asks(101)}; !slices.Equal(got, []string{open, open, open}) || len(w.waits.Waiting()) != 1 {
			t.Error("before its end is published:", got)
		}
		w.db.Port.Fail.Store(nil)
		if err := w.Desk.Lane.Retry(ctx); err != nil {
			t.Fatal(err)
		}
		if a := <-one; a.Disposition != publication.Rejected || a.Rejection.Reason != "CANCELLED" || a.Rejection.Detail == "" || a.Rejection.NextAction == "" {
			t.Errorf("%+v %+v", a, a.Rejection)
		}
		for range 2 { // whoever didn't hear the answer asks again
			if a, err := w.Cancel(ctx, attempttest.ID("cmd", 101)); err != nil || a.Disposition != publication.Released || a.Sequence == 0 {
				t.Error(a, err)
			}
		}
		if a := <-keep(ctx, 101); a.Disposition != publication.Rejected {
			t.Error("sent again:", a)
		}
		if now := w.waits.Waiting(); len(now) != 1 || now[0].Command != attempttest.ID("cmd", 102) || len(two) != 0 || len(w.items(t)) != 1 || w.sends[x] != 1 {
			t.Error("the other command:", now, w.sends)
		}
		if a, err := w.Cancel(ctx, attempttest.ID("cmd", 102)); err != nil || a.Disposition != publication.Released || (<-two).Rejection.Reason != "CANCELLED" {
			t.Error(a, err)
		}
		same := []<-chan publication.Answer{keep(ctx, 105), keep(ctx, 105)} // two callers sent it
		if got := asks(105); got != "RELEASED<nil>" || (<-same[0]).Rejection == nil || (<-same[1]).Rejection == nil {
			t.Error("not both end:", got)
		}
		w.db.Port.Fail.Store(&away)
		short, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if a, err := w.Desk.Lane.Submit(short, store.Command{ID: attempttest.ID("cmd", 106), Type: "test.keep", TypeVersion: 1, RequestDigest: x, Actor: attempttest.ID("act", 1), Correlation: "test"}, func(*store.View) (store.Write, error) {
			return store.Write{Rejected: &store.Rejection{Reason: "STALE_REVISION", Detail: "d", NextAction: "n"}, Events: []store.Event{{ID: attempttest.ID("evt", 106), Type: "test.refused", TypeVersion: 1, Subject: store.Ref{Kind: "command_result", ID: attempttest.ID("cmd", 106), Revision: 1}}}}, nil
		}); err != nil || a.Disposition != publication.Unresolved || asks(106) != never {
			t.Error("it is saved as rejected for another reason:", a, err, asks(106))
		}
		w.db.Port.Fail.Store(nil)
		if err := w.Desk.Lane.Retry(ctx); err != nil || asks(106) != never {
			t.Error("it is rejected for another reason:", err, asks(106))
		}
		// The end of one is saved, and that of the next has to wait behind it. Then the callers of both leave.
		w.db.Port.Fail.Store(&away)
		leaving, leave := context.WithCancel(ctx)
		five, six := keep(leaving, 107), keep(leaving, 108)
		if got := []string{asks(107), asks(108), asks(108)}; !slices.Equal(got, []string{open, open, open}) {
			t.Error("on their way:", got)
		}
		asked := make(chan error, 1)
		go func() { _, err := w.Cancel(ctx, attempttest.ID("cmd", 108)); asked <- err }()
		leave()
		if a, b := <-five, <-six; <-asked != ErrNotWaiting || a.Disposition != publication.Unresolved || b.Disposition != publication.Unresolved || asks(107) != open || asks(108) != never {
			t.Error("the first is saved, and the second never will be:", a, b, asks(107), asks(108))
		}
		w.db.Port.Fail.Store(nil)
		if err := w.Desk.Lane.Retry(ctx); err != nil || asks(107) != "RELEASED<nil>" {
			t.Error(err, asks(107))
		}
		gone, end := context.WithCancel(ctx)
		three := keep(gone, 104)
		if end(); (<-three).Disposition != publication.Unresolved {
			t.Error("a caller that has gone cancels nothing")
		}
		if a, err := w.allow(ctx, w.items(t)[0], 1); err != nil || a.Disposition != publication.Released {
			t.Fatal(a, err)
		}
		if _, err := w.Cancel(ctx, attempttest.ID("cmd", 500+w.commands)); err != ErrNotWaiting {
			t.Error("a command that is done:", err)
		}
		if err := w.db.Store.Close(); err != nil || asks(500) == never {
			t.Error("what is saved can't be read:", err, asks(500))
		}
		if err := w.db.Published.Read((*store.View).Discard); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Cancel(ctx, attempttest.ID("cmd", 102)); err == nil || err == ErrNotWaiting {
			t.Error("what can't be read:", err)
		}
	})
}

// A stop is recorded by the first publication after it, once, also after a restart in between.
func TestAStopIsRecordedAfterwards(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		path := filepath.Join(t.TempDir(), "stops")
		var failed []error
		run := func() (*Stops, func()) {
			s := &Stops{Path: path, Desk: w.Desk, Actor: w.Actor}
			ctx, end := context.WithCancel(ctx)
			go s.Run(ctx, func(err error) { failed = append(failed, err) })
			synctest.Wait()
			return s, func() { end(); synctest.Wait() }
		}
		list := func() (closed []string) {
			t.Helper()
			for state := range map[string]bool{"OPEN": true, "CLOSED": true} {
				if err := w.db.Published.Read(func(v *store.View) error {
					items, err := v.List(ctx, "attention_item", state, "", 100)
					for _, b := range items {
						var i attention.Item
						if err := json.Unmarshal(b, &i); err != nil {
							return err
						}
						if state == "OPEN" || i.Urgency != "INFORMATIONAL" || i.Answer != "NONE" {
							t.Errorf("%+v", i)
						}
						closed = append(closed, i.Parts["what_happened"].Facts)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			slices.Sort(closed)
			return closed
		}
		s, end := run()
		w.published(t)
		at := time.Now().UTC().Format(time.RFC3339)
		w.db.Port.Fail.Store(&away)
		if err := s.Note(errors.New("the storage refuses PriFly's key")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if len(list()) != 0 {
			t.Error("recorded while nothing can be published")
		}
		end()
		b, err := os.ReadFile(path)
		if err := errors.Join(err, os.WriteFile(path, append(b, `{"At":"2000`...), 0o600)); err != nil { // a crash cut a note short
			t.Fatal(err)
		}
		if err := s.Note(errors.New("a")); err != nil {
			t.Fatal(err)
		}
		w.restart(t)
		s, end = run()
		one := "At " + at + " saving stopped, and didn't go on by itself: the storage refuses PriFly's key"
		if got := list(); len(got) != 2 || got[0] != one || !strings.HasSuffix(got[1], ": a") {
			t.Fatal(got, failed)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Error("kept", err)
		}
		// The program ended after the record and before it forgot the note.
		end()
		if err := os.Mkdir(path, 0o700); err != nil { // it can't be read
			t.Fatal(err)
		}
		s, end = run()
		defer end()
		if err := errors.Join(os.Remove(path), os.WriteFile(path, b, 0o600)); err != nil || len(failed) != 1 {
			t.Fatal(err, failed)
		}
		time.Sleep(again + time.Second)
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || len(list()) != 2 {
			t.Error("not tried again, or recorded twice:", list())
		}
		w.db.Port.Fail.Store(&away)
		for _, why := range []string{"b", "c"} { // the second while the first waits to be recorded
			time.Sleep(time.Second)
			if err := s.Note(errors.New(why)); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		w.db.Port.Fail.Store(nil)
		if err := w.Desk.Lane.Retry(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(again + time.Second)
		if got := list(); len(got) != 4 || !strings.HasSuffix(got[2], ": b") || !strings.HasSuffix(got[3], ": c") {
			t.Error(got)
		}
		if err := (&Stops{Path: filepath.Join(path, "no", "folder")}).Note(errors.New("x")); err == nil {
			t.Error("a note that can't be kept")
		}
		// One note is blank, and the words of another have changed since its item was raised. Neither holds up the last one.
		failed = nil
		if _, err := s.Desk.Raise(ctx, store.Command{ID: attempttest.ID("cmd", 700), Actor: w.Actor, Correlation: "test"}, "saving_stopped", map[string]string{"at": "then", "why": "d"}, nil, attention.Problem{
			Condition: stopped + attempttest.ID("cmd", 700), Scope: []attention.Ref{{Kind: "actor", ID: w.Actor}}, Urgency: "INFORMATIONAL", NextAction: "Old words.", Answer: "NONE"}); err != nil {
			t.Fatal(err)
		}
		changed := fmt.Sprintf(`{"At":"2026-12-30T12:00:00Z","Why":"d","Raise":%q,"Done":%q}`+"\n", attempttest.ID("cmd", 700), attempttest.ID("cmd", 701))
		if err := errors.Join(os.WriteFile(path, []byte(changed), 0o600), s.Note(errors.New(" ")), s.Note(errors.New("e"))); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := list(); len(got) != 6 || !strings.HasSuffix(got[4], ": e") || !strings.HasSuffix(got[5], "At then saving stopped, and didn't go on by itself: d") || len(failed) != 2 || !errors.Is(failed[0], publication.ErrConflict) || !errors.Is(failed[1], attention.ErrBlank) {
			t.Error(got, failed)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Error("kept", err)
		}
	})
}

// Two stops are noted while the database is closed. Neither is forgotten, and both are recorded once it is open again.
func TestStopsWaitForAClosedDatabase(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		if err := errors.Join(w.db.Store.Copy(ctx, filepath.Join(w.db.Dir, "again")), w.db.Published.Read((*store.View).Discard), w.db.Store.Close()); err != nil {
			t.Fatal(err)
		}
		failed := 0
		s := &Stops{Path: filepath.Join(t.TempDir(), "stops"), Desk: w.Desk, Actor: w.Actor}
		if err := errors.Join(s.Note(errors.New("a")), s.Note(errors.New("b"))); err != nil {
			t.Fatal(err)
		}
		go s.Run(ctx, func(error) { failed++ })
		synctest.Wait()
		if _, err := os.Stat(s.Path); err != nil || failed == 0 {
			t.Fatal("forgotten, or nobody heard:", err, failed)
		}
		s.mu.Lock() // which Run takes before it reads them
		w.db = attempttest.Open(t, w.db.Dir, "again", attention.Types())
		w.Desk.Lane = w.db.Lane
		s.mu.Unlock()
		time.Sleep(again + time.Second)
		if err := w.db.Published.Read(func(v *store.View) error {
			items, err := v.List(ctx, "attention_item", "CLOSED", "", 100)
			if len(items) != 2 {
				t.Errorf("%d are recorded", len(items))
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	})
}
