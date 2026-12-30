package r2transport

import (
	"errors"
	"io"
	"maps"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestWhatTheStorageAnsweredInTheEnd(t *testing.T) {
	for want, statuses := range map[End][]int{Succeeded: {200, 206}, Failed: {0, 408, 429, 500, 503}, Refused: {400, 401, 403, 405, 409}, "404": {404}, "412": {412}, "307": {307}} {
		for _, s := range statuses {
			if got := endOf(Record{Status: s}); got != want {
				t.Errorf("%d is %q", s, got)
			}
			if got := endOf(Record{Status: s, Err: errors.New("cut")}); got != Failed {
				t.Errorf("a cut %d is %q", s, got)
			}
		}
	}
}

// A step of Litestream's sync: it may send each file once, whatever Litestream does by itself.
func TestAStepBoundsLitestream(t *testing.T) {
	w := newWorld(t)
	m := &Meter{}
	w.Charge = m.Charge
	send := func(r Request) error {
		resp, err := w.Send(t.Context(), "litestream", r)
		if err == nil {
			_, err = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		return err
	}
	file, list := put("db/1/x", 3), Request{Method: "GET", Query: query("list-type=2&prefix=db/1/")}
	if err := send(list); !errors.Is(err, ErrNoGrant) {
		t.Errorf("without a grant: %v", err)
	}
	for status, want := range map[int]End{503: Failed, 403: Refused, 412: "412"} {
		w.came = nil
		w.answer = func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == "PUT" {
				rw.WriteHeader(status)
			}
		}
		grant := opened(t, func(*Grant) {})
		step, err := grant.Reserve(Room{100, 10, 8}, 1)
		if err != nil {
			t.Fatal(err)
		}
		m.Use("litestream", step)
		for i := range 3 {
			if err := send(file); (err == nil) != (i == 0) || err != nil && !errors.Is(err, ErrNoRoom) {
				t.Errorf("send %d: %v", i, err)
			}
		}
		if err := send(list); err != nil {
			t.Error(err)
		}
		if ends := step.Ends(); len(ends) != 2 || ends[Asked{"PUT", "db/1/x", "", ""}] != want || ends[Asked{"GET", "", "list-type=2&prefix=db%2F1%2F", ""}] != Succeeded || step.left != (Room{97, 9, 6}) || len(w.came) != 2 {
			t.Errorf("%d: ends %v, left %+v, %d arrived", status, ends, step.left, len(w.came))
		}
		m.Use("litestream", nil)
		if err := send(list); !errors.Is(err, ErrNoGrant) {
			t.Errorf("after the step: %v", err)
		}
	}
}

func TestEveryRequestHasItsOwnEnd(t *testing.T) {
	step, err := opened(t, func(*Grant) {}).Reserve(Room{100, 10, 10}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[Asked]End{
		{"GET", "a/x", "", "bytes=0-1"}: Refused, {"GET", "a/x", "", "bytes=2-3"}: Succeeded, {"HEAD", "a/x", "", ""}: UnderWay,
		{"GET", "", "prefix=a%2F", ""}: Refused, {"GET", "", "prefix=a%2F&start-after=a%2Fx", ""}: Succeeded,
	}
	for i, r := range []Request{
		{Method: "GET", Key: "a/x", Header: headers("Range", "bytes=0-1")}, {Method: "GET", Key: "a/x", Header: headers("Range", "bytes=2-3")},
		{Method: "GET", Query: query("prefix=a/")}, {Method: "GET", Query: query("prefix=a/&start-after=a/x")}, {Method: "HEAD", Key: "a/x"},
	} {
		ended, err := step.Charge(r)
		if err != nil {
			t.Fatal(err)
		}
		if i < 4 {
			ended(Record{Status: []int{403, 206, 403, 200}[i]})
		}
	}
	clear(step.Ends()) // a copy
	if got := step.Ends(); !maps.Equal(got, want) {
		t.Errorf("ends %v", got)
	}
	again, err := step.Charge(Request{Method: "HEAD", Key: "a/x"}) // twice at once, and the later answer counts
	if err != nil {
		t.Fatal(err)
	}
	for i, end := range []End{UnderWay, "404"} {
		again(Record{Status: []int{200, 404}[i]})
		if got := step.Ends()[Asked{"HEAD", "a/x", "", ""}]; got != end {
			t.Errorf("after %d answers: %s", i+1, got)
		}
	}
}

func TestARequestStaysWithItsAccount(t *testing.T) {
	g, m := opened(t, func(*Grant) {}), &Meter{}
	one, err := g.Reserve(Room{10, 2, 2}, 0)
	two, err2 := g.Reserve(Room{10, 2, 2}, 0)
	m.Use("litestream", one)
	ended, err3 := m.Charge("litestream", put("a/x", 1))
	m.Use("litestream", two)
	if err := errors.Join(err, err2, err3); err != nil {
		t.Fatal(err)
	}
	ended(Record{Status: 200})
	if ends := one.Ends(); len(ends) != 1 || len(two.Ends()) != 0 || ends[Asked{"PUT", "a/x", "", ""}] != Succeeded || two.left != two.all {
		t.Errorf("ends %v and %v, left %+v", ends, two.Ends(), two.left)
	}
	if _, err := m.Charge("factory", put("a/x", 1)); !errors.Is(err, ErrNoGrant) {
		t.Errorf("another client: %v", err)
	}
}

func TestWhatAGrantSpentIsFinalOnlyAtItsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := opened(t, func(*Grant) {})
		ticket, err := a.Reserve(Room{200, 20, 20}, 0)
		step, err2 := ticket.Reserve(Room{100, 10, 10}, 0)
		ended, err3 := step.Charge(put("a/x", 7))
		direct, err4 := a.Charge(put("a/y", 5))
		if err := errors.Join(err, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
		if err := charge(step, put("a/z", 101)); !errors.Is(err, ErrNoRoom) { // leaves no trace
			t.Error(err)
		}
		for i, next := range []func(){func() { time.Sleep(10 * time.Minute) }, func() { direct(Record{}) }, ticket.Release, step.Release, step.Release, func() { ended(Record{Err: errors.New("cut")}) }} {
			if used, final := a.Spent(); final || used != (Room{1 << 30, 4096, 10_000}) {
				t.Errorf("before %d: %+v, %t", i, used, final)
			}
			next()
		}
		if used, final := a.Spent(); !final || used != (Room{12, 2, 2}) {
			t.Errorf("at the end: %+v, %t", used, final)
		}
		if ends := step.Ends(); len(ends) != 1 || ends[Asked{"PUT", "a/x", "", ""}] != Failed || len(ticket.Ends()) != 0 {
			t.Errorf("ends %v, and the ticket's %v", ends, ticket.Ends())
		}
		if _, final := ticket.Spent(); final {
			t.Error("a part has no end of its own")
		}
		early := opened(t, func(*Grant) {})
		if _, final := early.Spent(); final {
			t.Error("a grant that still lasts")
		}
	})
}

// Steps follow each other while four senders go on. A step that is over is charged for nothing more.
func TestStepsChangeWhileOthersSend(t *testing.T) {
	a, m := opened(t, func(*Grant) {}), &Meter{}
	ticket, err := a.Reserve(Room{0, 0, 10_000}, 0)
	if err != nil {
		t.Fatal(err)
	}
	a.until = time.Time{} // the grant is over, but not the ticket
	var sent atomic.Int64
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			for n := 0; n < 500 && !t.Failed(); {
				ended, err := m.Charge("litestream", Request{Method: "GET", Key: "a/x"})
				if err == nil {
					ended(Record{Status: 200})
					sent.Add(1)
					n++
				} else if !errors.Is(err, ErrNoGrant) {
					t.Errorf("charged to a step that is over: %v", err)
				}
			}
		})
	}
	for sent.Load() < 2000 && !t.Failed() {
		step, err := ticket.Reserve(Room{0, 0, 2000}, 0)
		if err != nil {
			t.Fatal(err)
		}
		m.Use("litestream", step)
		for range 20 {
			step.Ends()
			if _, final := a.Spent(); final {
				t.Error("a final sum while a step is open")
			}
		}
		m.Use("litestream", nil)
		step.Release()
	}
	all.Wait()
	ticket.Release()
	if used, final := a.Spent(); !final || used != (Room{0, 0, 2000}) {
		t.Errorf("at the end: %+v, %t", used, final)
	}
}

func TestEveryoneWhoWaitsForRoomHears(t *testing.T) {
	var m Meter
	var all sync.WaitGroup
	for range 3 { // with nobody waiting, and again after somebody did
		m.Wake()
		first, second := m.More(), m.More()
		select {
		case <-first:
			t.Fatal("woken before there is room")
		default:
		}
		for range 4 {
			all.Go(m.Wake)
			all.Go(func() { m.More() })
		}
		all.Wait()
		<-first
		<-second
	}
}
