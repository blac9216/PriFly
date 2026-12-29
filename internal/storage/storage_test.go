package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// fake is a storage with one object and a list of what happens to each send, the last one for every further send.
type fake struct {
	// "ok", a status, "lost" (applied, no answer), "gone" (no answer), "hang" (applied, no answer in 60 s), "full" (the
	// accounting refuses), "end" (503 after 60 s, and the caller gives up), "left" (a hang, and the caller gives up after
	// 1 s), "cut" (applied, but the answer breaks off), or a status with " cut"
	script []string
	stored []byte
	there  bool
	sent   []string
	at     []time.Duration
	start  time.Time
	stop   func()
}

func (f *fake) Send(ctx context.Context, r Request) (Answer, error) {
	if f.start.IsZero() {
		f.start = time.Now()
	}
	do := "ok"
	if len(f.script) > 0 {
		do = f.script[0]
		if len(f.script) > 1 {
			f.script = f.script[1:]
		}
	}
	if do == "full" {
		return Answer{}, errors.New("no room")
	}
	what := "read"
	if r.Create {
		what = "create"
	}
	f.sent, f.at = append(f.sent, what), append(f.at, time.Since(f.start))
	apply := func() Answer {
		switch {
		case !r.Create && !f.there:
			return Answer{Status: 404}
		case !r.Create:
			return Answer{Status: 200, Body: f.stored[:min(int64(len(f.stored)), r.Limit)]}
		case f.there:
			return Answer{Status: 412}
		}
		f.there, f.stored = true, r.Body
		return Answer{Status: 200}
	}
	switch do {
	case "ok":
		return apply(), nil
	case "lost":
		apply()
		return Answer{Err: errors.New("closed")}, nil
	case "gone":
		return Answer{Err: errors.New("closed")}, nil
	case "hang":
		apply()
		time.Sleep(60 * time.Second)
		return Answer{Err: errors.New("no progress")}, nil
	case "cut":
		a := apply()
		a.Body, a.Err = a.Body[:len(a.Body)/2], errors.New("cut short")
		return a, nil
	case "left":
		time.AfterFunc(time.Second, f.stop)
		select {
		case <-ctx.Done():
		case <-time.After(60 * time.Second):
			f.sent = append(f.sent, "and hung on")
		}
		return Answer{Err: errors.New("no answer")}, nil
	case "end":
		time.Sleep(60 * time.Second)
		f.stop()
		return Answer{Status: 503}, nil
	}
	do, cut := strings.CutSuffix(do, " cut")
	status, _ := strconv.Atoi(do)
	if cut {
		return Answer{Status: status, Err: errors.New("cut short")}, nil
	}
	return Answer{Status: status}, nil
}

// is says whether err is want, and none of the other three things that can happen to a request.
func is(err, want error) bool {
	for _, e := range []error{ErrRanOut, ErrFinal, ErrOtherBytes, ErrRefused} {
		if errors.Is(err, e) != (e == want) {
			return false
		}
	}
	return errors.Is(err, want)
}

func TestCreate(t *testing.T) {
	many := func(n int, s string, then ...string) []string { return append(slices.Repeat([]string{s}, n), then...) }
	c4 := "create create create create"
	type one struct {
		script []string
		there  string // what is stored before, if anything
		sends  int
		want   error
		sent   string
	}
	cases := map[string]one{
		"at once":                      {nil, "", 4, nil, "create read"},
		"408, then applied, no answer": {[]string{"408", "lost", "ok"}, "", 4, nil, "create create create read"},
		"never":                        {many(1, "500"), "", 4, ErrRanOut, c4 + " read"},
		"the last look finds it":       {[]string{"gone", "gone", "gone", "lost", "ok"}, "", 4, nil, c4 + " read"},
		"a hang ends the round":        {[]string{"hang", "ok"}, "", 4, nil, "create read"},
		"one send only":                {many(1, "503"), "", 1, ErrRanOut, "create read"},
		"never more than four":         {many(1, "503"), "", 9, ErrRanOut, c4 + " read"},
		"the read-back never works":    {[]string{"ok", "503"}, "", 4, ErrRanOut, "create read read read read"},
		"403 after a 503":              {[]string{"503", "403"}, "", 4, ErrFinal, "create create"},
		"there already":                {nil, "body", 4, nil, "create read"},
		"other bytes there":            {nil, "bodz", 4, ErrOtherBytes, "create read"},
		"fewer bytes there":            {nil, "bod", 4, ErrOtherBytes, "create read"},
		"more bytes there":             {nil, "body and more", 4, ErrOtherBytes, "create read"},
		"other bytes, seen last":       {[]string{"503", "503", "503", "503", "ok"}, "body and more", 4, ErrOtherBytes, c4 + " read"},
		"no room":                      {many(1, "full"), "", 4, ErrRefused, ""},
		"no room for a second":         {[]string{"503", "full"}, "", 4, ErrRefused, "create"},
		"no room for the read-back":    {[]string{"ok", "full"}, "", 4, ErrRefused, "create"},
		"no room for the last look":    {many(4, "503", "full"), "", 4, ErrRanOut, c4},
		"the last look fails":          {many(4, "503", "403"), "body", 4, ErrRanOut, c4 + " read"},
		"the last look is cut short":   {many(4, "503", "cut"), "body", 4, ErrRanOut, c4 + " read"},
		"left at the first send":       {many(1, "left"), "", 4, context.Canceled, "create"},
		"left at the second send":      {[]string{"503", "left"}, "", 4, context.Canceled, "create create"},
		"left at the last look":        {many(4, "503", "left"), "", 4, context.Canceled, c4 + " read"},
		"left at the read-back":        {[]string{"ok", "left"}, "", 4, context.Canceled, "create read"},
		"left at the second read-back": {[]string{"ok", "503", "left"}, "", 4, context.Canceled, "create read read"},
		"the caller gives up":          {many(1, "end"), "", 4, context.Canceled, "create"},
		"and it was the only send":     {many(1, "end"), "", 1, context.Canceled, "create"},
		"and at the last look":         {many(4, "503", "end"), "", 4, context.Canceled, c4 + " read"},
	}
	for _, s := range []string{"408", "429", "500", "503", "599", "gone", "cut", "403 cut"} { // temporary, wherever it comes
		cases[s+" once"] = one{[]string{s, "ok"}, "", 4, nil, "create create read"}
		cases[s+" three times"] = one{many(3, s, "ok"), "", 4, nil, c4 + " read"}
		cases[s+" once at the read-back"] = one{[]string{"ok", s, "ok"}, "", 4, nil, "create read read"}
		cases[s+" three times at the read-back"] = one{append([]string{"ok"}, many(3, s, "ok")...), "", 4, nil, "create read read read read"}
	}
	for _, s := range []string{"201", "206", "301", "400", "401", "403", "404", "409", "499"} { // final, wherever it comes
		cases[s] = one{many(1, s), "", 4, ErrFinal, "create"}
		cases[s+" at the read-back"] = one{[]string{"ok", s}, "", 4, ErrFinal, "create read"}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				f := &fake{script: c.script, stored: []byte(c.there), there: c.there != "", stop: cancel}
				err := Create(ctx, f, "k", "text/plain", []byte("body"), c.sends)
				if got := strings.Join(f.sent, " "); !is(err, c.want) || got != c.sent {
					t.Errorf("got %v after %q, want %v after %q", err, got, c.want, c.sent)
				}
				if c.there != "" && string(f.stored) != c.there {
					t.Errorf("what was there became %q", f.stored)
				}
			})
		})
	}
}

func TestARoundKeepsItsTimes(t *testing.T) {
	var seen [3][]time.Duration
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			f := &fake{script: []string{"503"}}
			if _, err := Read(context.Background(), f, "k", 4); !errors.Is(err, ErrRanOut) || len(f.at) != 4 {
				t.Fatalf("got %v after %v", err, f.at)
			}
			for i, least := range []time.Duration{1100, 2200, 4400} {
				if d := f.at[i+1] - f.at[i]; d < least*time.Millisecond || d > (least+500)*time.Millisecond {
					t.Errorf("send %d came %v after the one before", i+2, d)
				}
				seen[i] = append(seen[i], f.at[i+1]-f.at[i])
			}
		})
	}
	for i, waits := range seen { // each has its own random part
		slices.Sort(waits)
		if waits[49]-waits[0] < 250*time.Millisecond || len(slices.Compact(waits)) < 25 {
			t.Errorf("wait %d is hardly random: %v", i+1, waits)
		}
	}
	// A slow send counts from its start. No send starts later than 10 s after the first, whether the one before ended
	// too late or the next one's turn comes too late.
	for _, takes := range [][]time.Duration{{10100}, {9900, 500}, {4000, 4000, 1000}} {
		synctest.Test(t, func(t *testing.T) {
			n, all, start := 0, time.Duration(0), time.Now()
			slow := transport(func(context.Context, Request) (Answer, error) {
				d := takes[min(n, len(takes)-1)] * time.Millisecond
				n, all = n+1, all+d
				time.Sleep(d)
				return Answer{Status: 503}, nil
			})
			if _, err := Read(context.Background(), slow, "k", 4); !errors.Is(err, ErrRanOut) || n != len(takes) || time.Since(start) != all {
				t.Errorf("%d sends in %v: %v", n, time.Since(start), err)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) { // giving up doesn't wait for the next send, and then nothing more goes out
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		if _, err := Read(ctx, &fake{script: []string{"503"}}, "k", 4); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
			t.Errorf("ended after %v: %v", time.Since(start), err)
		}
		f := &fake{}
		if _, err := Read(ctx, f, "k", 4); !errors.Is(err, context.DeadlineExceeded) || f.sent != nil {
			t.Errorf("sent %q for nobody: %v", f.sent, err)
		}
	})
}

type transport func(context.Context, Request) (Answer, error)

func (f transport) Send(ctx context.Context, r Request) (Answer, error) { return f(ctx, r) }

func TestRead(t *testing.T) {
	var got Request
	body, err := Read(context.Background(), transport(func(_ context.Context, r Request) (Answer, error) {
		got = r
		return Answer{Status: 200, Body: []byte("x")}, nil
	}), "k", 7)
	if string(body) != "x" || err != nil || got.Create || got.Key != "k" || got.Limit != 7 {
		t.Errorf("got %q, %v from %+v", body, err, got)
	}
}

// TestWhatACreateSends has the bytes and the names of its two requests, for a body and for an empty one.
func TestWhatACreateSends(t *testing.T) {
	for _, body := range []string{"body", ""} {
		sent := ""
		err := Create(context.Background(), transport(func(_ context.Context, r Request) (Answer, error) {
			sent += fmt.Sprintf("%t %s %q %q %d|", r.Create, r.Key, r.MediaType, r.Body, r.Limit)
			return Answer{Status: 200, Body: []byte(body)}, nil
		}), "k", "text/plain", []byte(body), 1)
		if want := fmt.Sprintf(`true k "text/plain" %q 0|false k "" "" %d|`, body, len(body)+1); err != nil || sent != want {
			t.Errorf("sent %s, not %s: %v", sent, want, err)
		}
	}
}
