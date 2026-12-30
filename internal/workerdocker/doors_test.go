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

// While something may be left, retiring fails, and the records say what.
func TestWhatIsNotProvedGone(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.fill(t, 3)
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
		e.change(func() { e.stays, e.refuse, e.lose = false, nil, "" })
	}
	late := &box{ID: "x", Name: "late", Labels: map[string]string{label: att(3)}}
	e.before = func(call string) {
		if strings.HasPrefix(call, "GET /containers/json") {
			e.change(func() { e.boxes = []*box{late} })
		}
	}
	if err := s.Retire(ctx, att(3)); err == nil || !strings.Contains(err.Error(), "still has containers/x") {
		t.Error("each time there is one more: ", err)
	}
	e.before = nil
	// Now only the storage is away.
	r.db.Port.Fail.Store(new(context.CancelFunc(func() {})))
	for range 2 {
		short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		if err := s.Retire(short, att(3)); err == nil || !strings.Contains(err.Error(), "only saving that is missing") || e.has() != "" || !strings.Contains(r.steps(t), "a:START_ARMED") {
			t.Error(err, e.has(), r.steps(t))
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
