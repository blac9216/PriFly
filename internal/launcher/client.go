//go:build linux

// Package launcher speaks to the container engine that runs the attempts. Only the launcher may use it.
//
// It has fixed calls and no general one. Each request goes on a connection of its own and is sent at most once.
package launcher

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	api        = "/v1.52" // of the Docker Engine API. It fixes the names of the settings read back.
	callLimit  = 30 * time.Second
	replyLimit = 4 << 20 // bytes, the headers included
)

// Outcome says what is known about a call that did not succeed.
type Outcome string

const (
	Refused Outcome = "refused" // it did nothing: it was not sent, or the engine refused it. Create can differ: see there.
	Unknown Outcome = "unknown" // no usable reply came in time: it may have worked, or may yet. Never repeat a change.
)

// Error is every error that a call returns.
type Error struct {
	Call    string // "create" or "inspect"
	Outcome Outcome
	ID      string // the container the call was about. From Create: one that was made.
	Setting string // from Create: the first setting that was not read back as asked for
	Status  int    // the engine's HTTP status, or 0 if none came. 404 means that there is no such container or image.
	Err     error
}

func (e *Error) Error() string {
	return fmt.Sprintf("launcher: %s %s (container %q): %v", e.Call, e.Outcome, e.ID, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// Client uses the engine on one socket.
type Client struct {
	engine string
	limit  time.Duration // for each call
}

// New returns a client for the engine that listens on the socket. It does not connect yet.
func New(engine string) (*Client, error) {
	if !filepath.IsAbs(engine) {
		return nil, fmt.Errorf("launcher: the socket %q is not an absolute path", engine)
	}
	return &Client{engine, callLimit}, nil
}

// send makes one request, once, and returns the body of a reply with the status want.
func (c *Client) send(ctx context.Context, call, method, path string, body []byte, want int) ([]byte, *Error) {
	fail := func(o Outcome, status int, err error) ([]byte, *Error) {
		return nil, &Error{Call: call, Outcome: o, Status: status, Err: err}
	}
	request, err := http.NewRequest(method, "http://engine"+api+path, bytes.NewReader(body))
	if err != nil {
		return fail(Refused, 0, err)
	}
	request.Header.Set("Content-Type", "application/json")
	ctx, cancel := context.WithTimeout(ctx, c.limit)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", c.engine)
	if err != nil {
		return fail(Refused, 0, err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })()
	// Not http.Client: it can send a request again by itself, and does not say whether one was sent.
	if err := request.Write(conn); err != nil {
		return fail(Unknown, 0, err)
	}
	limited := &io.LimitedReader{R: conn, N: replyLimit}
	reply, err := http.ReadResponse(bufio.NewReader(limited), request)
	if err != nil {
		return fail(Unknown, 0, err)
	}
	data, err := io.ReadAll(reply.Body)
	if err == nil && limited.N == 0 {
		err = errors.New("the reply is too long")
	}
	switch {
	case err != nil:
		return fail(Unknown, reply.StatusCode, err)
	case reply.StatusCode == want:
		return data, nil
	}
	outcome := Unknown
	if reply.StatusCode >= 300 && reply.StatusCode < 500 {
		outcome = Refused
	}
	return fail(outcome, reply.StatusCode, fmt.Errorf("the engine answered %d: %.300q", reply.StatusCode, data))
}

var exactID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// State is what a container has done so far.
type State string

const (
	NeverStarted State = "never started"
	Running      State = "running" // or paused
	Ended        State = "ended"
)

// Container is one container as the engine described it.
type Container struct {
	ID, Name, Image    string
	Config, HostConfig map[string]any // its settings, by the engine's names
	Mounts             []map[string]any
	Networks           []string // their names, sorted
	State              State
	Started, Finished  time.Time // zero if it did not happen
}

// Label returns the value of one label, or "".
func (c Container) Label(key string) string {
	labels, _ := c.Config["Labels"].(map[string]any)
	value, _ := labels[key].(string)
	return value
}

// Inspect reads one container by its exact ID. The engine would also take a name or the first part of an ID.
func (c *Client) Inspect(ctx context.Context, id string) (Container, error) {
	if !exactID.MatchString(id) {
		return Container{}, &Error{Call: "inspect", Outcome: Refused, ID: id, Err: errors.New("not an exact container ID")}
	}
	data, failed := c.send(ctx, "inspect", "GET", "/containers/"+id+"/json", nil, http.StatusOK)
	if failed != nil {
		failed.ID = id
		return Container{}, failed
	}
	got, err := parse(data)
	if err == nil && got.ID != id {
		err = errors.New("it describes another container")
	}
	if err != nil {
		return Container{}, &Error{Call: "inspect", Outcome: Unknown, ID: id, Status: http.StatusOK, Err: fmt.Errorf("unusable reply: %w", err)}
	}
	return got, nil
}

func parse(data []byte) (Container, error) {
	var got struct {
		Container
		State struct { // hides Container's
			Running               *bool
			StartedAt, FinishedAt *time.Time
		}
		NetworkSettings struct{ Networks map[string]any }
	}
	if err := json.Unmarshal(data, &got); err != nil {
		return Container{}, err
	}
	c, state := got.Container, got.State
	if state.Running == nil || state.StartedAt == nil || state.FinishedAt == nil || c.Config == nil || c.HostConfig == nil || c.Mounts == nil {
		return Container{}, errors.New("a part is missing")
	}
	c.Name = strings.TrimPrefix(c.Name, "/")
	c.Networks = slices.Sorted(maps.Keys(got.NetworkSettings.Networks))
	c.Started, c.Finished = *state.StartedAt, *state.FinishedAt
	switch {
	case *state.Running:
		c.State = Running
	case c.Started.IsZero():
		c.State = NeverStarted
	default:
		c.State = Ended
	}
	return c, nil
}
