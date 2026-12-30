package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// record is a storage with one object, which only updates change. do says what happens to each request, "ok" after its end:
// "ok"; a status; "lost" (applied, no answer) and "lost503"; "gone" (no answer); "hang" (applied, no answer for 60 s);
// "slow" (a read of 9 s) and "lag" (of 2 s); "untagged" (no tag in the answer); "full" (the accounting refuses); "end" (the caller gives up); and before "+", "other" puts another object there first.
type record struct {
	do        []string
	body, tag string
	sent      []string
	at        []time.Duration
	start     time.Time
	stop      func()
	busy      time.Duration // until there is a place for a write
	late      bool          // the place comes even when nobody waits any more
	taken     int
}

func (f *record) Place(ctx context.Context) (func(), error) {
	if f.late {
		ctx = context.WithoutCancel(ctx)
	}
	select {
	case <-time.After(f.busy):
		f.taken++
		return func() { f.taken-- }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *record) Send(_ context.Context, r Request) (Answer, error) {
	if f.start.IsZero() {
		f.start = time.Now()
	}
	do := "ok"
	if len(f.do) > 0 {
		do, f.do = f.do[0], f.do[1:]
	}
	if rest, other := strings.CutPrefix(do, "other+"); other {
		do, f.body, f.tag = rest, "newer", "t9"
	}
	if do == "full" {
		return Answer{}, errors.New("no room")
	}
	what := "read"
	if r.On != "" {
		what = "send"
	}
	if (r.On != "") != (f.taken == 1) {
		what += " with the wrong places"
	}
	f.sent, f.at = append(f.sent, what), append(f.at, time.Since(f.start))
	a := Answer{Status: 200, Tag: f.tag, Body: []byte(f.body[:min(len(f.body), int(r.Limit))])}
	switch apply := do == "ok" || do == "hang" || do == "untagged" || strings.HasPrefix(do, "lost"); {
	case r.On != "" && r.On != f.tag:
		a = Answer{Status: 412}
	case r.On != "" && apply:
		f.body, f.tag = string(r.Body), "t2"
		a = Answer{Status: 200, Tag: f.tag}
	}
	switch do {
	case "untagged":
		a.Tag = ""
	case "slow":
		time.Sleep(9 * time.Second)
	case "lag":
		time.Sleep(2 * time.Second)
	case "ok":
	case "hang":
		time.Sleep(time.Minute)
		fallthrough
	case "lost", "gone":
		return Answer{Err: errors.New("closed")}, nil
	case "end":
		f.stop()
		fallthrough
	default:
		return Answer{Status: map[string]int{"401": 401, "403": 403, "404": 404, "412": 412, "429": 429, "500": 500, "503": 503, "lost503": 503, "end": 503}[do]}, nil
	}
	return a, nil
}

func TestAnUpdate(t *testing.T) {
	kinds := map[string]error{"": nil, "lost": ErrLost, "overtaken": ErrOvertaken, "unknown": ErrRanOut, "final": ErrFinal, "refused": ErrRefused, "cancelled": context.Canceled}
	for name, c := range map[string]struct {
		later bool // it was sent before
		do    string
		want  string
		sent  string
	}{
		"at once":                              {false, "ok", "", "send"},
		"a lost race":                          {false, "other+ok", "lost", "send"},
		"applied, no answer":                   {false, "lost", "", "send read"},
		"applied, 503":                         {false, "lost503", "", "send read"},
		"not applied, 503":                     {false, "503", "", "send read send"},
		"not applied, 429 and 500":             {false, "429 ok 500", "", "send read send read send"},
		"no answer, four times":                {false, "gone ok gone ok gone ok gone ok", "unknown", "send read send read send read send read"},
		"the last one was applied":             {false, "503 ok 503 ok 503 ok lost ok", "", "send read send read send read send read"},
		"the read fails, and takes the turn":   {false, "503 503 ok", "", "send read read send"},
		"no read works":                        {false, "503 503 503 503 503", "unknown", "send read read read read"},
		"applied, and a successor on it":       {false, "lost other+ok", "overtaken", "send read"},
		"not applied, and another in place":    {false, "503 other+ok", "overtaken", "send read"},
		"applied late, just before the repeat": {false, "503 ok 412", "overtaken", "send read send read"},
		"another, between read and repeat":     {false, "503 ok other+ok", "overtaken", "send read send read"},
		"and then no read works":               {false, "503 ok other+ok 503 ok", "unknown", "send read send read"},
		"the most in a first round":            {false, "503 ok 503 ok 503 ok 412 503 ok", "unknown", "send read send read send read send read"},
		"a read past the round's time":         {false, "503 slow", "unknown", "send read read"},
		"it is gone":                           {false, "503 404", "overtaken", "send read"},
		"a hang, applied":                      {false, "hang ok", "", "send read"},
		"stored, but without a tag":            {false, "untagged ok", "", "send read"},
		"a read without a tag":                 {false, "503 untagged", "final", "send read"},
		"refused":                              {false, "403", "final", "send"},
		"refused later":                        {false, "503 ok 401", "final", "send read send"},
		"the read is refused":                  {false, "503 403", "final", "send read"},
		"no room":                              {false, "full", "refused", ""},
		"no room for the repeat":               {false, "gone ok full", "refused", "send read"}, // still sent once
		"no room for the read":                 {false, "503 full", "refused", "send"},
		"the caller gives up":                  {false, "end", "cancelled", "send"},
		"the caller gives up at the read":      {false, "503 end", "cancelled", "send read"},
		"the caller gives up at the last send": {false, "503 ok 503 ok 503 ok end", "cancelled", "send read send read send read send"},
		"later: there already":                 {true, "", "", "read"},
		"later: not applied so far":            {true, "ok", "", "read send"},
		"later: a 412 is no lost race":         {true, "ok other+ok ok", "overtaken", "read send read"},
		"later: another in place":              {true, "other+ok", "overtaken", "read"},
		"later: one send, and one last read":   {true, "503 503 503 ok 503 ok", "unknown", "read read read read send read"},
		"later: the most, after a 412":         {true, "503 503 503 ok 412 503 ok", "unknown", "read read read read send read"},
		"later: applied, no answer":            {true, "ok lost ok", "", "read send read"},
		"later: no read works":                 {true, "503 503 503 503", "unknown", "read read read read"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &record{do: strings.Fields(c.do), body: "old", tag: "t1"}
				u := &Update{Key: "k", MediaType: "x/y", Body: []byte("new"), On: "t1", Sent: c.later}
				if name == "later: there already" {
					f.body, f.tag = "new", "t2"
				}
				var ctx context.Context
				ctx, f.stop = context.WithCancel(t.Context())
				defer f.stop()
				began := time.Now()
				tag, err := u.Round(ctx, f)
				if !errors.Is(err, kinds[c.want]) || (err == nil) != (c.want == "") || (tag == "t2") != (err == nil) || strings.Join(f.sent, " ") != c.sent {
					t.Errorf("tag %q, %v; sent %v", tag, err, f.sent)
				}
				waited := time.Since(began)
				if u.Sent != (c.later || strings.Contains(c.sent, "send")) || f.taken != 0 || c.want == "cancelled" && len(f.sent) < 3 && waited > 2*time.Second ||
					name == "the read fails, and takes the turn" && f.at[2]-f.at[1] < repeatAfter[1] {
					t.Errorf("sent %t, %d places kept, after %s", u.Sent, f.taken, waited)
				}
			})
		})
	}
}

func TestWhenAnUpdateIsSentAgain(t *testing.T) {
	b, tag, err := ReadTagged(t.Context(), &record{body: "old", tag: "t1"}, "k", 2)
	if _, none := (&Update{Body: []byte("new")}).Round(t.Context(), nil); string(b) != "ol" || tag != "t1" || err != nil || none == nil {
		t.Errorf("read %q, %q, %v; an update that names no tag: %v", b, tag, err, none)
	}
	synctest.Test(t, func(t *testing.T) {
		gaps := [3]map[time.Duration]bool{{}, {}, {}}
		for i := range 200 {
			f := &record{do: strings.Fields("gone ok gone ok gone ok gone ok"), body: "old", tag: "t1", busy: 20 * time.Second, late: i%2 == 0}
			(&Update{Body: []byte("new"), On: "t1"}).Round(t.Context(), f) // the wait for the first place isn't the round's
			if len(f.at) != 3 || f.taken != 0 || !f.late && f.at[2] != repeatWindow {
				t.Fatalf("sent %v", f.sent) // no second place within the time
			}
			f = &record{do: strings.Fields("gone lag gone lag gone ok"), body: "old", tag: "t1"}
			(&Update{Body: []byte("new"), On: "t1"}).Round(t.Context(), f)
			if len(f.at) != 6 || f.at[5] != f.at[4] {
				t.Fatalf("sent %v at %v", f.sent, f.at) // the fourth would start too late, and nobody waits for it
			}
			f.do, f.at, f.start, f.busy, f.sent = strings.Fields("gone ok gone ok gone ok gone ok"), nil, time.Time{}, 0, nil
			(&Update{Body: []byte("new"), On: "t1"}).Round(t.Context(), f)
			for i, after := range repeatAfter {
				if gap := f.at[2*i+2] - f.at[2*i]; gap < after || gap >= after+repeatJitter {
					t.Fatalf("repeat %d after %s", i+1, gap)
				} else {
					gaps[i][gap] = true
				}
			}
			if f.at[6] >= repeatWindow {
				t.Fatalf("a send after %s", f.at[6])
			}
		}
		if min(len(gaps[0]), len(gaps[1]), len(gaps[2])) < 100 {
			t.Error("the pauses are not random")
		}
	})
}
