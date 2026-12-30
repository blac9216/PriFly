//go:build linux

package launcher

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRemove(t *testing.T) {
	const look, stop, remove = "GET /v1.52/containers/ID/json\n", "POST /v1.52/containers/ID/stop?t=10\n", "DELETE /v1.52/containers/ID?force=1\n"
	for name, c := range map[string]struct {
		attempt, label string
		stop           int
		gone           int // from which look on
		fails          int // the look that gets no usable answer
		want           string
		outcome        Outcome
	}{
		"it stops":               {"a1", "a1", 204, 2, 0, look + stop + remove + look, ""},
		"it never started":       {"a1", "a1", 304, 2, 0, look + stop + remove + look, ""},
		"it stops only by force": {"a1", "a1", 500, 3, 0, look + stop + remove + look + look, ""},
		"it was gone":            {"a1", "a1", 404, 1, 0, look, ""},
		"the engine fails once":  {"a1", "a1", 204, 3, 2, look + stop + remove + look + look, ""},
		"it stays":               {"a1", "a1", 204, 99, 0, look + stop + remove + look, Unknown},
		"another attempt's":      {"a2", "a1", 204, 99, 0, look, Refused},
		"no attempt's":           {"a1", "", 204, 99, 0, look, Refused},
		"without an attempt":     {"", "", 204, 99, 0, look, Refused},
		"the engine says 500":    {"a1", "a1", 204, 99, 1, look, Refused},
	} {
		looks := 0
		permits := ""
		e, s, l, _ := serve(t, me, me+1, func(w http.ResponseWriter, r *http.Request) {
			_, err := os.Stat(permits + "/" + id + ".used")
			if r.Method != "GET" && err != nil {
				t.Errorf("%s: %s while a permit still counts", name, r.URL)
			}
			switch {
			case strings.Contains(r.URL.Path, "/stop"):
				w.WriteHeader(c.stop)
			case r.Method == "DELETE":
				w.WriteHeader(204)
			default:
				if looks++; looks >= c.gone {
					w.WriteHeader(404)
				} else if looks == c.fails {
					w.WriteHeader(500)
				} else {
					say(strings.Replace(described(true, "2026-12-27T10:00:00Z", never), `"a1"`, `"`+c.label+`"`, 1))(w, r)
				}
			}
		})
		if permits = string(s.Permits); c.gone == 99 {
			e.proof = 3 * closer
		}
		err := l.Remove(context.Background(), c.attempt, id)
		if f, _ := err.(*Error); (f == nil) != (c.outcome == "") || f != nil && (f.Outcome != c.outcome || f.Call != "remove" || f.ID != id) {
			t.Errorf("%s: %v", name, err)
		}
		if got := strings.ReplaceAll(e.sent(), id, "ID"); got != c.want && !(c.outcome == Unknown && strings.HasPrefix(got, c.want+look)) {
			t.Errorf("%s: sent\n%s", name, got)
		}
	}
}

// Its caller is gone after a moment, and the launcher removes the container all the same.
func TestARemovalOutlivesItsCaller(t *testing.T) {
	removed := make(chan bool)
	_, _, l, _ := serve(t, me, me+1, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "POST":
			time.Sleep(200 * time.Millisecond)
		case "DELETE":
			close(removed)
			w.WriteHeader(204)
		default:
			say(described(true, "2026-12-27T10:00:00Z", never))(w, r)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := l.Remove(ctx, "a1", id); err == nil || err.(*Error).Outcome != Unknown {
		t.Error(err)
	}
	select {
	case <-removed:
	case <-time.After(10 * time.Second):
		t.Error("it is still there")
	}
}

// A permit that was there before the withdrawal, or comes after it, starts nothing.
func TestAWithdrawnPermitStartsNothing(t *testing.T) {
	for _, before := range []bool{true, false} {
		p, e := Permits(t.TempDir()), fake(t, status(204, ""))
		if before {
			must(0, p.Grant("a1", id))
		}
		must(0, errors.Join(p.Withdraw("a1", id), p.Withdraw("a1", id)))
		if !before {
			p.Grant("a1", id)
		}
		if err := e.StartOnce(context.Background(), p, "a1", id); !errors.Is(err, ErrUsed) || e.sent() != "" {
			t.Errorf("%v, sent %q", err, e.sent())
		}
	}
}

func TestNothingIsStoppedWithoutAnIDOrAWithdrawal(t *testing.T) {
	e, s, l, _ := serve(t, me, me+1, say(described(true, "2026-12-27T10:00:00Z", never)))
	for _, bad := range []string{"", "one", id[:12]} {
		if one, two := e.Remove(context.Background(), bad), l.Remove(context.Background(), "a1", bad); !refused(one, "remove") || !refused(two, "remove") || e.sent() != "" {
			t.Errorf("%q: %v, %v, sent %q", bad, one, two, e.sent())
		}
	}
	os.RemoveAll(string(s.Permits)) // so the withdrawal can't be saved
	if err := l.Remove(context.Background(), "a1", id); !refused(err, "remove") || strings.Contains(e.sent(), "stop") {
		t.Errorf("%v, sent %q", err, e.sent())
	}
}
