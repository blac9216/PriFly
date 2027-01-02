//go:build linux

package workerdocker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/store"
)

// An image is loaded once, and only what the engine says it has then counts.
func TestLoad(t *testing.T) {
	e := &engine{images: map[string]string{}}
	s := &Doors{Engine: listen(t, e)}
	opened := 0
	give := func(what string) func() (io.ReadCloser, error) {
		return func() (io.ReadCloser, error) { opened++; return io.NopCloser(strings.NewReader(what)), nil }
	}
	if err := s.Load(ctx, img, give("another")); err == nil || !strings.Contains(err.Error(), "didn't hold") {
		t.Error(err)
	}
	broken := errors.New("it can't be opened")
	if err := s.Load(ctx, img, func() (io.ReadCloser, error) { return nil, broken }); err != broken {
		t.Error(err)
	}
	must(t, s.Load(ctx, img, give(img)))
	must(t, s.Load(ctx, img, give(img)))
	if opened != 2 {
		t.Error(opened)
	}
	if err := s.Load(ctx, "alpine", give("alpine")); err == nil {
		t.Error("a name isn't a digest")
	}
	e.change(func() { e.images[img] = "sha256:" + strings.Repeat("b", 64) })
	if err := s.Load(ctx, img, give(img)); err == nil || opened != 2 {
		t.Error("another image counts: ", err, opened)
	}
	e.change(func() { e.refuse = map[string]int{"GET /images": 500} })
	if err := s.Load(ctx, img, give(img)); err == nil || opened != 2 {
		t.Error(err, opened)
	}
}

// has is all that the engine has, but for images.
func (e *engine) has() string {
	var out []string
	for _, b := range slices.Concat(e.boxes, e.nets, e.volumes) {
		out = append(out, b.Name)
	}
	return strings.Join(out, " ")
}

// fill gives attempt n a container that runs, a network and a volume.
func (s *Doors) fill(t *testing.T, n int) {
	t.Helper()
	s.mine(t, n)
	s.want(t, n, "POST /containers/create?name=a", image, 201, "")
	s.want(t, n, "POST /containers/a/start", nil, 204, "")
	s.want(t, n, "POST /networks/create", object{"Name": "n"}, 201, "")
	s.want(t, n, "POST /volumes/create", object{"Name": "v"}, 201, "")
}

// Whatever became of a create or a start, retiring proves that nothing is left, and only then says so in the records.
func TestRetireLeavesNothing(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.fill(t, 3)
	theirs, steps := e.has(), r.steps(t)
	for n, lose := range map[int]string{4: "POST /containers/", 6: "DELETE"} {
		s.fill(t, n)
		e.change(func() { e.lose = lose })
		s.want(t, n, "POST /containers/create?name=b", image, map[int]int{4: 500, 6: 201}[n], "")
		s.want(t, n, "POST /containers/a/start", nil, map[int]int{4: 500, 6: 204}[n], "")
		if got := r.steps(t); strings.Contains(got, "b:CREATE_ARMED@1") != (n == 4) || strings.Count(e.has(), att(n)) != 4 {
			t.Error(got, e.has())
		}
		d, before := s.open[att(n)], r.steps(t)
		if n == 6 { // as after a restart of this process, and its label doesn't matter
			delete(s.open, att(n))
			e.change(func() { e.boxes[1].Labels = nil })
		}
		early := func(call string) {
			if got := r.steps(t); got != before {
				t.Error("it is retired before all is gone: ", call, got)
			}
		}
		e.change(func() { e.before = early })
		must(t, s.Retire(ctx, att(n)))
		e.change(func() { e.before, e.lose = nil, "" })
		if e.has() != theirs || r.steps(t) != steps || s.open[att(n)] != nil || d.closed.Load() != (n == 4) || !strings.Contains(fmt.Sprint(e.calls), "?force=1&v=1") {
			t.Error(e.has(), r.steps(t))
		}
	}
	e.change(func() { e.boxes = nil }) // another engine took its place, or somebody removed it
	must(t, s.Retire(ctx, att(3)))
	if e.has() != "" || r.steps(t) != "" {
		t.Error(e.has(), r.steps(t))
	}
}

// begins tries all that begins something new for attempt n, and wants it refused. Its container a is there.
func (s *Doors) begins(t *testing.T, n int, says string) {
	t.Helper()
	for call, body := range map[string]object{"/containers/create": image, "/containers/a/start": nil, "/networks/create": {"Name": "x"}, "/volumes/create": {"Name": "x"}} {
		s.want(t, n, "POST "+call, body, 503, says)
	}
}

// While something may be left, retiring fails, the records say what, and nothing new begins there for anyone.
func TestWhatIsNotProvedGone(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.fill(t, 3)
	s.fill(t, 4)
	for i, fault := range []func(){
		func() { e.refuse, e.boxes[0].Labels = map[string]int{"DELETE /containers": 204}, nil }, // it stays, and only its ID says whose it is
		func() { e.stays = true },
		func() { e.refuse = map[string]int{"DELETE": 500} },
		func() { e.lose = "GET /containers" },
		func() { e.refuse = map[string]int{"GET /containers/0": 500} },
		func() { e.refuse = map[string]int{"DELETE /networks": 204} },
		func() { e.refuse = map[string]int{"GET /volumes": 500} },
	} {
		e.change(fault)
		if err := s.Retire(ctx, att(3)); err == nil || !strings.Contains(r.steps(t), "a:START_ARMED") {
			t.Error(i, err, r.steps(t))
		}
		s.begins(t, 4, "new Docker work waits")
		if err := s.begin(&Door{Access: Access{Attempt: att(6)}}); !errors.Is(err, ErrDirty) {
			t.Error(i, err)
		}
		e.change(func() { e.stays, e.refuse, e.lose = false, nil, "" })
		s.want(t, 4, "GET /containers/json", nil, 200, `"/a"`) // what only looks goes on
		if got, err := s.Affected(ctx); len(got) != 0 || err != nil || s.Dirty() != "" {
			t.Error("it isn't DIRTY yet: ", got, err, s.Dirty())
		}
	}
	late := func(call string) {
		if strings.HasPrefix(call, "GET /containers/json") {
			e.change(func() {
				e.boxes = append(e.boxes, &box{ID: "x", Name: "late", Labels: map[string]string{label: att(3)}})
			})
		}
	}
	e.change(func() { e.before = late })
	if err := s.Retire(ctx, att(3)); err == nil || !strings.Contains(err.Error(), "still has containers/x") {
		t.Error("each time there is one more: ", err)
	}
	e.change(func() { e.before = nil })
	// Now only the storage is away. That is nothing to anyone else, however long it is.
	defer func() { now = time.Now }()
	r.db.Port.Fail.Store(new(context.CancelFunc(func() {})))
	for late := range 3 {
		now = func() time.Time { return time.Now().Add(time.Duration(late) * Patience) }
		short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		if err := s.Retire(short, att(3)); err == nil || !strings.Contains(err.Error(), "only saving that is missing") || strings.Contains(e.has(), att(3)) || !strings.Contains(r.steps(t), "a:START_ARMED") {
			t.Error(err, e.has(), r.steps(t))
		}
		if got, err := s.Affected(ctx); len(got) != 0 || errors.Join(err, s.Clean()) != nil || s.Dirty() != "" {
			t.Error(got, err, s.Clean(), s.Dirty())
		}
		stop()
	}
	must(t, r.Published.Read(func(v *store.View) error { return v.Close() }))
	if err := s.Retire(ctx, att(3)); err == nil || strings.Contains(err.Error(), "only saving") {
		t.Error("it isn't known what it had: ", err)
	}
}

// What an attempt left that is over goes, however late it came, and so do images that nobody keeps.
func TestSettle(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.fill(t, 3)
	s.fill(t, 4)
	other := "sha256:" + strings.Repeat("b", 64)
	must(t, s.Load(ctx, other, func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(other)), nil }))
	broken := errors.New("broken")
	for _, fails := range []int{1, 7} { // asked for the first time, and for the images
		asked := 0
		err := s.Settle(ctx, func() (map[string][]string, error) {
			if asked++; asked == fails {
				return nil, broken
			}
			return map[string][]string{att(4): {Uses, Image + img}, att(3): nil}, nil
		})
		if !errors.Is(err, broken) || strings.Count(e.has(), " ") != 5 || len(e.images) != 2 {
			t.Error("it goes on without knowing who is held: ", err, e.has(), e.images)
		}
	}
	held := func() (map[string][]string, error) {
		return map[string][]string{att(4): {"work/x", Uses, Image + img}}, nil
	}
	for _, call := range []string{"GET /networks", "GET /images/json", "DELETE /images"} {
		e.change(func() { e.refuse = map[string]int{call: 500} })
		if err := s.Settle(ctx, held); err == nil {
			t.Error("something may be there still: ", call)
		}
	}
	e.change(func() { e.refuse = nil })
	must(t, s.Settle(ctx, held))
	if want := fmt.Sprintf("%s.a %[1]s.n %[1]s.v", att(4)); e.has() != want || !maps.Equal(e.images, map[string]string{img: img}) {
		t.Error(e.has(), e.images)
	}
}

// What an attempt makes while Settle looks stays. An image that one loads meanwhile is there afterwards.
func TestSettleBesideANewAttempt(t *testing.T) {
	s, e := doors(t, begin(t).Keeper)
	for _, list := range []string{"GET /containers/json?", "GET /networks?", "GET /volumes?", "GET /images/json?"} {
		held, has, its := map[string][]string{}, map[string]string{img: img}, []*box{{ID: "new", Name: "new", Labels: map[string]string{label: att(5)}}}
		begins := func(call string) {
			if strings.HasPrefix(call, list) && len(held) == 0 {
				held[att(5)] = []string{Image + img}
				e.change(func() { e.boxes, e.nets, e.volumes, e.images = its, slices.Clone(its), slices.Clone(its), has })
			}
		}
		e.change(func() { e.before = begins })
		if err := s.Settle(ctx, func() (map[string][]string, error) { return maps.Clone(held), nil }); err != nil || e.has() != "new new new" || len(e.images) != 1 {
			t.Fatal(err, list, e.has(), e.images)
		}
	}
	loaded, open := make(chan error, 1), func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(img)), nil }
	loads := func(call string) {
		if strings.HasPrefix(call, "DELETE /images") {
			go func() { loaded <- s.Load(ctx, img, open) }()
			time.Sleep(200 * time.Millisecond) // enough for one that doesn't wait
		}
	}
	e.change(func() { e.before = loads })
	must(t, s.Settle(ctx, func() (map[string][]string, error) { return nil, nil }))
	if must(t, <-loaded); len(e.images) != 1 {
		t.Error("the image went after it was loaded")
	}
}

// A load can take long. Settle doesn't wait for it, and another load waits only as long as it may.
func TestNobodyWaitsForALoad(t *testing.T) {
	s, e := doors(t, begin(t).Keeper)
	e.change(func() { e.images = map[string]string{"sha256:old": "sha256:old"} })
	within, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if err := s.Load(ctx, img, func() (io.ReadCloser, error) {
		must(t, s.Settle(ctx, func() (map[string][]string, error) { return nil, nil }))
		return nil, s.Load(within, img, nil)
	}); !errors.Is(err, context.DeadlineExceeded) || len(e.images) != 1 {
		t.Error(err, e.images)
	}
}
