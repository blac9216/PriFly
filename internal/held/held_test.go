package held

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx context.Context // of the running test

func digest(body string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(body))) }

// world is a storage that answers each send of a file with status, and a published state.
type world struct {
	*Keeper
	Uploads *artifacts.Uploads
	waits   *artifacts.Waits
	db      *attempttest.DB
	sending sync.Mutex
	status  map[string]int // by digest. 0 is 200
	objects map[string][]byte
	sends   map[string]int
	named   bool
	blind   error // published state can't be read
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
		w := &world{db: attempttest.Open(t, dir, "seed", attention.Types()), status: map[string]int{}, objects: map[string][]byte{}, sends: map[string]int{}}
		t.Cleanup(func() { synctest.Wait(); w.db.Published.Read((*store.View).Discard) })
		w.Keeper = &Keeper{Desk: &attention.Desk{Lane: w.db.Lane, Now: time.Now}, Actor: attempttest.ID("act", 9)}
		w.Uploads = &artifacts.Uploads{Prefix: "a/", Grants: w, OnHold: w.OnHold, Named: func(context.Context, string) (bool, error) { return w.named, w.blind }}
		w.waits = artifacts.Watch(w.Uploads)
		go w.Run(ctx)
		test(t, w)
	})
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

func TestTheOwnerHearsOfAHold(t *testing.T) {
	in(t, func(t *testing.T, w *world) {
		x := digest("x")
		w.status[x] = 503
		w.put(ctx, 1, "x")
		w.put(ctx, 2, "x")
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

// A commit that had no effect tells nobody. It is made again.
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
		w.put(ctx, 1, "x")
		w.exec(t, "DROP TRIGGER unclear")
		time.Sleep(29 * time.Second)
		if len(w.items(t)) != 0 {
			t.Fatal("told by a commit that had no effect, or too soon", w.items(t))
		}
		time.Sleep(2 * time.Second)
		if len(w.items(t)) != 2 {
			t.Fatal("not both are told", w.items(t))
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
		if got := w.items(t); len(got) != 0 {
			t.Fatal("told in a closed database", got)
		}
		time.Sleep(25 * time.Second)
		if got := w.items(t); len(got) != 2 {
			t.Fatal("not both are told", got)
		}
	})
}
