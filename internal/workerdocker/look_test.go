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
	if len(e.calls) != 2 {
		t.Error(e.calls)
	}
	mine, theirs := fmt.Sprintf(`[{"Id":%q,"Labels":{"prifly.attempt":%q},"Names":["/web"]}]`, two, att(4)), "prifly.attempt="+att(3)
	for filters, want := range map[string]string{"": mine, "null": mine, " null ": mine, "{}": mine, `{"label":["prifly.attempt"]}`: mine, `{"label":["` + theirs + `"]}`: "[]", `{"label":{"` + theirs + `":true}}`: "[]", `{"label":{"` + theirs + `":false}}`: mine} {
		if got := s.want(t, 4, "GET /containers/json?all=1&filters="+url.QueryEscape(filters), nil, 200, ""); strings.TrimSpace(got) != want {
			t.Errorf("%s: %s, want %s", filters, got, want)
		}
	}
	s.want(t, 4, "GET /containers/json?filters=x", nil, 403, "can't be read")
	s.want(t, 4, `GET /containers/json?filters={"name":"web"}`, nil, 403, "can't be read")
	s.want(t, 4, "GET /containers/json?x=1", nil, 403, "it can't be chosen")
}

// What the engine is asked, and says, is what the Worker asked and gets, but for the names.
func TestWhatIsHandedOn(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	d := s.mine(t, 3)
	s.want(t, 3, "POST /containers/create?name=web", image, 201, "")
	id, asked := e.boxes[0].ID, ""
	e.does = map[string]http.HandlerFunc{}
	answer := func(call, kind, text string) {
		e.change(func() {
			e.does[call] = func(w http.ResponseWriter, r *http.Request) {
				asked = r.URL.RawQuery
				w.Header().Set("Content-Type", kind)
				io.WriteString(w, text)
			}
		})
	}
	names := fmt.Sprintf(`{"Name":"/%s.web","Tree":%q,"Cache":%q,"None":"","Long":%065536d}`, att(3), d.Tree, d.Cache, 0)
	for call, c := range map[string][3]string{ // its query, the kind of answer, and whether it is changed
		"GET json": {"size=1", "application/json", "yes"}, "GET logs": {"details=1&follow=1&since=1&stderr=1&stdout=1&tail=1&timestamps=1&until=1", "application/vnd.docker.raw-stream", ""}, "GET top": {"ps_args=-ef", "application/json", ""},
		"POST stop": {"signal=INT&t=3", "application/json", "yes"}, "POST kill": {"signal=INT", "application/json", "yes"}, "POST wait": {"condition=removed", "application/json", "yes"},
		"POST attach": {"detachKeys=x&logs=1&stderr=1&stdin=1&stdout=1&stream=1", "application/vnd.docker.raw-stream", ""}, "POST resize": {"h=1&w=2", "text/plain", ""}} {
		method, action, _ := strings.Cut(call, " ")
		answer(method+" /containers/"+id+"/"+action, c[1], names)
		want := names
		if c[2] != "" {
			want = fmt.Sprintf(`{"Name":"/web","Tree":"/work/tree","Cache":"/work/cache","None":"","Long":%065536d}`, 0)
		}
		if got := s.want(t, 3, method+" /containers/web/"+action+"?"+c[0], nil, 200, ""); got != want || asked != c[0] {
			t.Errorf("%s: asked %s, and says %.300s (%d), want %.300s", call, asked, got, len(got), want)
		}
	}
	d.Tree, d.Cache = "", "" // it has no folders
	if got := s.want(t, 3, "GET /containers/web/json", nil, 200, ""); !strings.Contains(got, `"None":""`) {
		t.Error(got)
	}
	answer("GET /events", "application/json", "")
	s.want(t, 3, "GET /events?since=1&until=2&filters="+url.QueryEscape(`{"type":["x"]}`), nil, 200, "")
	if want := `{"label":["prifly.attempt=` + att(3) + `"],"type":["x"]}`; asked != (url.Values{"filters": {want}, "since": {"1"}, "until": {"2"}}).Encode() {
		t.Errorf("%s, want %s", asked, want)
	}
	e.change(func() { e.does, e.refuse = nil, map[string]int{"GET": 500, "POST": 409} })
	s.want(t, 3, "GET /containers/web/json", nil, 500, "refused")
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

// Each line of a list that goes on comes at once. A terminal goes both ways, also after one side has said all. Both end
// with their client, and with the door.
func TestWhatGoesOn(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	d := s.mine(t, 3)
	s.want(t, 3, "POST /containers/create?name=web", image, 201, "")
	defer func(was time.Duration) { timeout = was }(timeout)
	timeout = 200 * time.Millisecond
	ended := make(chan string, 9)
	e.does = map[string]http.HandlerFunc{
		"GET /events": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", cmp.Or(r.Header.Get("Accept"), "application/json"))
			for range 2 {
				fmt.Fprintf(w, "{\"name\":\"%s.web\"}\n", att(3))
				w.(http.Flusher).Flush()
				time.Sleep(2 * timeout) // it goes on for longer than a call that ends by itself
			}
			<-r.Context().Done()
			ended <- "events"
		},
		"POST /containers/" + e.boxes[0].ID + "/attach": func(w http.ResponseWriter, _ *http.Request) {
			c, in, _ := http.NewResponseController(w).Hijack()
			defer c.Close()
			io.WriteString(c, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			all, err := io.ReadAll(in)
			fmt.Fprintf(c, "all of %s", all)
			if _, err2 := io.Copy(io.Discard, in); err == nil && err2 == nil {
				ended <- "attach"
			}
		}}
	ask := func(call string) (*net.UnixConn, *bufio.Reader) {
		c, err := net.Dial("unix", filepath.Join(s.Given, att(3), Socket))
		must(t, err)
		c.SetDeadline(time.Now().Add(10 * time.Second))
		io.WriteString(c, call+" HTTP/1.1\r\nHost: door\r\nAccept: application/x-ndjson\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		return c.(*net.UnixConn), bufio.NewReader(c)
	}
	c, from := ask("GET /events")
	a, err := http.ReadResponse(from, nil)
	must(t, err)
	for lines := bufio.NewReader(a.Body); len(ended) < 2; ended <- "a line" {
		if line, err := lines.ReadString('\n'); line != "{\"name\":\"web\"}\n" {
			t.Fatal(line, err)
		}
	}
	c.Close()
	c, from = ask("POST /containers/web/attach?stream=1")
	a, err = http.ReadResponse(from, nil)
	must(t, err)
	io.WriteString(c, "what it was told")
	c.CloseWrite()
	if got, err := io.ReadAll(from); a.StatusCode != 101 || string(got) != "all of what it was told" || err != nil {
		t.Error(a.StatusCode, string(got), err)
	}
	_, from = ask("POST /containers/web/attach?stream=1")
	_, err = http.ReadResponse(from, nil)
	must(t, err)
	d.shut()
	if n, err := from.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Error("the terminal is open after the end: ", n, err)
	}
	for range 5 { // two lines, and three calls
		<-ended
	}
}
