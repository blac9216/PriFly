//go:build linux

package workerdocker

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An attempt sees and reaches only what is its own, however it names it. The engine isn't asked for another one's.
func TestTwoAttempts(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	for n := 3; n <= 4; n++ {
		s.mine(t, n)
		s.want(t, n, "POST /containers/create?name=web", image, 201, "")
	}
	one, two := e.boxes[0].ID, e.boxes[1].ID
	for _, call := range []string{"GET /containers/%s/json", "GET /containers/%s/logs", "GET /containers/%s/top", "POST /containers/%s/stop", "POST /containers/%s/kill", "POST /containers/%s/wait", "POST /containers/%s/attach", "POST /containers/%s/resize"} {
		for _, what := range []string{one, att(3) + ".web", "x"} {
			s.want(t, 4, fmt.Sprintf(call, what), nil, 404, "No such container")
		}
		s.want(t, 4, fmt.Sprintf(call+"?x=1", "web"), nil, 403, "it can't be chosen")
	}
	for _, key := range []string{"before", "since", "container"} {
		s.want(t, 4, fmt.Sprintf("GET /containers/json?filters={%q:[%q]}", key, one), nil, 404, "No such container")
	}
	if len(e.calls) != 2 {
		t.Error(e.calls)
	}
	mine, theirs := fmt.Sprintf(`[{"Id":%q,"Labels":{"prifly.attempt":%q},"Names":["/web"]}]`, two, att(4)), "prifly.attempt="+att(3)
	for filters, want := range map[string]string{"": mine, "null": mine, " null ": mine, "{}": mine, `{"label":["prifly.attempt"]}`: mine, `{"label":["` + theirs + `"]}`: "[]", `{"label":{"` + theirs + `":true}}`: "[]", `{"label":{"` + theirs + `":false}}`: mine} {
		if got := s.want(t, 4, "GET /containers/json?all=1&filters="+url.QueryEscape(filters), nil, 200, ""); strings.TrimSpace(got) != want {
			t.Errorf("%s: %s, want %s", filters, got, want)
		}
	}
	for query, says := range map[string]string{"containers/json?filters=x": "can't be read", `containers/json?filters={"name":"web"}`: "can't be read", "containers/json?x=1": "it can't be chosen", `containers/json?filters={"name":["("]}`: "asked for by", `events?filters={"name":["web"]}`: "asked for by"} {
		s.want(t, 4, "GET /"+query, nil, 403, says)
	}
}

// What the engine is asked, and says, is what the Worker asked and gets, but for the names.
func TestWhatIsHandedOn(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	d := s.mine(t, 3)
	s.want(t, 3, "POST /containers/create?name=web", image, 201, "")
	id, asked, kind, names := e.boxes[0].ID, "", "", ""
	e.does = func(w http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.URL.String()
		w.Header().Set("Content-Type", kind)
		io.WriteString(w, names)
	}
	names = fmt.Sprintf(`{"Name":"/%s.web","Tree":"%s","Cache":"no %[3]s: %[3]s2","None":"","Long":%065536[4]d}`, att(3), d.Tree, d.Cache, 0)
	for call, c := range map[string][3]string{ // its query, the kind of answer, and whether it is changed
		"GET json": {"size=1", "application/json", "yes"}, "GET logs": {"details=1&follow=1&since=1&stderr=1&stdout=1&tail=1&timestamps=1&until=1", "application/vnd.docker.raw-stream", ""}, "GET top": {"ps_args=-ef", "application/json", ""},
		"POST stop": {"signal=INT&t=3", "application/json", "yes"}, "POST kill": {"signal=INT", "application/json", "yes"}, "POST wait": {"condition=removed", "application/json", "yes"},
		"POST attach": {"detachKeys=x&logs=1&stderr=1&stdin=1&stdout=1&stream=1", "application/vnd.docker.raw-stream", ""}, "POST resize": {"h=1&w=2", "text/plain", ""}} {
		method, action, _ := strings.Cut(call, " ")
		want := names
		if kind = c[1]; c[2] != "" {
			want = fmt.Sprintf(`{"Name":"/web","Tree":"/work/tree","Cache":"no /work/cache: %s2","None":"","Long":%065536d}`, d.Cache, 0)
		}
		got := s.want(t, 3, method+" /containers/web/"+action+"?"+c[0], nil, 200, "")
		if full := method + " " + api + "/containers/" + id + "/" + action + "?" + c[0]; got != want || asked != full {
			t.Errorf("asked %s, want %s, and says %.300s (%d), want %.300s", asked, full, got, len(got), want)
		}
	}
	s.want(t, 3, "GET /events?since=1&until=2&filters="+url.QueryEscape(`{"type":["x"],"before":["web"],"since":["web"],"container":["web"]}`), nil, 200, "")
	want := fmt.Sprintf(`{"before":[%q],"container":[%[1]q],"label":["prifly.attempt=%s"],"since":[%[1]q],"type":["x"]}`, id, att(3))
	if want = "GET " + api + "/events?" + (url.Values{"filters": {want}, "since": {"1"}, "until": {"2"}}).Encode(); asked != want {
		t.Errorf("%s, want %s", asked, want)
	}
	e.change(func() { e.does, e.refuse, d.Tree, d.Cache = nil, map[string]int{"GET": 500, "POST": 409}, "", "" }) // and it has no folders
	s.want(t, 3, "GET /containers/web/json", nil, 500, `"refused"`)
	s.want(t, 3, "POST /containers/web/kill", nil, 409, "refused")
	d.engine.Socket += "x"
	s.want(t, 3, "GET /containers/web/json", nil, 500, "no such file")
}

// One that removed itself when it ended makes room, for its name and for the number, and its record is retired.
func TestAContainerThatRemovedItself(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.mine(t, 3)
	s.mine(t, 4)
	for n := range most {
		e.change(func() { e.lose = map[int]string{most - 1: "POST"}[n] }) // nobody knows of the last one
		s.want(t, 3, fmt.Sprint("POST /containers/create?name=c", n), image, map[bool]int{false: 201, true: 500}[n == most-1], "")
	}
	e.change(func() { e.lose = "" })
	s.want(t, 4, "POST /containers/create?name=other", image, 201, "")
	s.want(t, 3, "POST /containers/create?name=c8", image, 409, "at most 8")
	s.want(t, 3, "POST /containers/create?name=c0", image, 409, "of this name")
	e.change(func() { e.boxes = e.boxes[2:] })
	for _, call := range []string{"GET /containers/json", "GET /containers/0"} {
		e.change(func() { e.refuse = map[string]int{call: 500} })
		s.want(t, 3, "POST /containers/create?name=c8", image, 500, "refused")
	}
	e.change(func() { e.refuse = nil })
	s.want(t, 3, "POST /containers/create?name=c0", image, 201, "")
	s.want(t, 3, "POST /containers/create?name=c8", image, 201, "")
	if got := r.steps(t); strings.Count(got, "@2") != most || strings.Contains(got, "c1:") || !strings.Contains(got, "c7:CREATE_ARMED@1") {
		t.Error(got)
	}
}

// What goes on comes at once, in both directions, also after one side has said all. It ends with its client, and with the door.
func TestWhatGoesOn(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	d := s.mine(t, 3)
	s.want(t, 3, "POST /containers/create?name=web", image, 201, "")
	defer func(was time.Duration) { timeout = was }(timeout)
	timeout = 200 * time.Millisecond
	ended, silent := make(chan string, 9), make(chan bool)
	e.does = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == api+"/events" {
			w.Header().Set("Content-Type", cmp.Or(r.Header.Get("Accept"), "application/json"))
			for range 2 {
				fmt.Fprintf(w, "{\"name\":\"%s.web\"}\n", att(3))
				w.(http.Flusher).Flush()
				time.Sleep(2 * timeout) // it goes on for longer than a call that ends by itself
			}
			<-r.Context().Done()
			ended <- "events"
			return
		}
		c, in, _ := http.NewResponseController(w).Hijack()
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		if r.URL.Query().Has("logs") { // it reads nothing
			<-t.Context().Done()
			return
		}
		all, err := io.ReadAll(in)
		<-silent
		fmt.Fprintf(c, "all of %s", all)
		if _, err2 := io.Copy(io.Discard, in); err == nil && err2 == nil {
			ended <- "attach"
		}
	}
	ask := func(call string) (*net.UnixConn, *bufio.Reader, *http.Response) {
		c, err := net.Dial("unix", filepath.Join(s.Given, att(3), Socket))
		must(t, err)
		c.SetDeadline(time.Now().Add(10 * time.Second))
		io.WriteString(c, call+" HTTP/1.1\r\nHost: door\r\nAccept: application/x-ndjson\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		from := bufio.NewReader(c)
		a, _ := http.ReadResponse(from, nil)
		return c.(*net.UnixConn), from, a
	}
	c, _, a := ask("GET /events")
	for lines := bufio.NewReader(a.Body); len(ended) < 2; ended <- "a line" {
		if line, err := lines.ReadString('\n'); line != "{\"name\":\"web\"}\n" {
			t.Fatal(line, err)
		}
	}
	c.Close()
	c, from, a := ask("POST /containers/web/attach?stream=1")
	io.WriteString(c, "what it was told")
	c.CloseWrite()
	time.Sleep(4 * time.Second) // its client is still there, also after the next look
	close(silent)
	if got, err := io.ReadAll(from); a.StatusCode != 101 || string(got) != "all of what it was told" || err != nil {
		t.Error(a.StatusCode, string(got), err)
	}
	for range atOnce { // of a container that is silent and reads nothing
		if c, _, a = ask("POST /containers/web/attach?logs=1"); a == nil {
			t.Fatal("no answer")
		}
		c.SetDeadline(time.Now().Add(5 * time.Millisecond))
		c.Write(make([]byte, 1<<20))
		c.Close()
	}
	for a = nil; a == nil; time.Sleep(timeout) { // until there is room again
		_, _, a = ask("GET /_ping")
	}
	_, from, _ = ask("POST /containers/web/attach?stream=1")
	d.shut()
	if n, err := from.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Error("the terminal is open after the end: ", n, err)
	}
	for range 5 { // two lines, and three calls
		<-ended
	}
}
