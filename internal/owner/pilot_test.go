package owner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOnlyTheOwnerOpensPilot(t *testing.T) {
	near, pilot := net.Pipe()
	send := func(s *Server, initiative string) net.Conn {
		at := t.TempDir() + "/s"
		l, err := net.Listen("unix", at)
		conn, err2 := net.Dial("unix", at)
		if err = errors.Join(err, err2); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		s.Wait = 100 * time.Millisecond
		go s.Serve(l)
		json.NewEncoder(conn).Encode(Request{Operation: "pilot", Initiative: initiative, Fresh: true})
		return conn
	}
	open := func(_ context.Context, initiative string, fresh bool) (net.Conn, error) {
		if initiative != "ini_1" || !fresh {
			return nil, errors.New("it is another's")
		}
		return near, nil
	}
	ask := func(s *Server, initiative, want string) (net.Conn, *bufio.Reader) {
		conn := send(s, initiative)
		from := bufio.NewReader(conn)
		if got, err := from.ReadString('\n'); !strings.Contains(got, want) {
			t.Errorf("want %s, got %q, %v", want, got, err)
		}
		return conn, from
	}
	me := uint32(os.Getuid())
	ask(&Server{User: me + 1, Pilot: open}, "ini_1", "may ask nothing here")
	ask(&Server{User: me, Pilot: open}, "ini_2", `"refused":"it is another's"`)
	ask(&Server{User: me}, "ini_1", "no command ID") // nothing answers it yet
	conn, shown := ask(&Server{User: me, Pilot: open}, "ini_1", `"disposition":"OPEN"`)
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

	near, pilot = net.Pipe() // and an owner who left before Pilot was there
	pilot.SetDeadline(time.Now().Add(5 * time.Second))
	gone := make(chan struct{})
	send(&Server{User: me, Pilot: func(ctx context.Context, i string, f bool) (net.Conn, error) { <-gone; return open(ctx, i, f) }}, "ini_1").Close()
	close(gone)
	if _, err := pilot.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("nobody talks, and the talk goes on: %v", err)
	}
}
