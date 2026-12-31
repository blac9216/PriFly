package owner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOnlyTheOwnerOpensPilot(t *testing.T) {
	near, pilot := net.Pipe()
	ask := func(user uint32, initiative, want string) (net.Conn, *bufio.Reader) {
		l, err := net.Listen("unix", t.TempDir()+"/s")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		go (&Server{User: user, Wait: 100 * time.Millisecond, Pilot: func(_ context.Context, initiative string, fresh bool) (net.Conn, error) {
			if initiative != "ini_1" || !fresh {
				return nil, errors.New("it is another's")
			}
			return near, nil
		}}).Serve(l)
		conn, err := net.Dial("unix", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		json.NewEncoder(conn).Encode(Request{Operation: "pilot", Initiative: initiative, Fresh: true})
		from := bufio.NewReader(conn)
		if got, err := from.ReadString('\n'); !strings.Contains(got, want) {
			t.Errorf("want %s, got %q, %v", want, got, err)
		}
		return conn, from
	}
	me := uint32(os.Getuid())
	ask(me+1, "ini_1", "may ask nothing here")
	ask(me, "ini_2", `"refused":"it is another's"`)
	conn, shown := ask(me, "ini_1", `"disposition":"OPEN"`)
	time.Sleep(200 * time.Millisecond) // a talk has no limit of its own
	pilot.SetDeadline(time.Now().Add(5 * time.Second))
	go conn.Write([]byte("typed\n"))
	if got, err := bufio.NewReader(pilot).ReadString('\n'); got != "typed\n" {
		t.Errorf("typed %q, %v", got, err)
	}
	go pilot.Write([]byte("shown\n"))
	if got, err := shown.ReadString('\n'); got != "shown\n" {
		t.Errorf("shown %q, %v", got, err)
	}
	conn.Close()
	if _, err := pilot.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the owner left, and the talk goes on: %v", err)
	}
}
