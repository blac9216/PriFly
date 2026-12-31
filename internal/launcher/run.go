//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// List reads every container that has an AttemptLabel, whatever its state. One that is removed meanwhile is left out.
// If one can't be read, the list fails.
func (c *Client) List(ctx context.Context) ([]Container, error) {
	filters := url.QueryEscape(`{"label":["` + AttemptLabel + `"]}`)
	data, _, failed := c.send(ctx, "list", "GET", "/containers/json?all=1&filters="+filters, nil, http.StatusOK)
	if failed != nil {
		return nil, failed
	}
	var found []struct{ ID string }
	if err := json.Unmarshal(data, &found); err != nil || found == nil {
		return nil, &Error{Call: "list", Outcome: Unknown, Status: http.StatusOK, Err: errors.New("the reply is not a list")}
	}
	var all []Container
	for _, one := range found {
		got, err := c.Inspect(ctx, one.ID)
		if e, ok := err.(*Error); ok && e.Status == http.StatusNotFound {
			continue
		} else if err != nil {
			return nil, err
		}
		all = append(all, got)
	}
	return all, nil
}

// Attach returns what the container's terminal shows from now on, until it ends or the caller closes it.
// It asks for no input. Attach before Start, or the first output can be lost: the engine keeps none.
// If the container had already ended, nothing comes and the output never ends. Inspect after attaching tells.
func (c *Client) Attach(ctx context.Context, id string) (io.ReadCloser, error) {
	_, stream, failed := c.byID(ctx, "attach", "POST", id, "attach?stream=1&stdout=1&stderr=1", http.StatusSwitchingProtocols)
	if failed != nil {
		return nil, failed
	}
	return stream, nil
}

// Talk is Attach for Pilot's container. What it returns is an io.Writer too, and what is written goes to the terminal as
// typed. The engine would keep Ctrl-P back, as the start of its own way to leave, so that way is Ctrl-], which nobody sends.
// A write fails if the container takes too little of it within the limit of a call.
func (c *Client) Talk(ctx context.Context, id string) (io.ReadCloser, error) {
	_, stream, failed := c.byID(ctx, "talk", "POST", id, "attach?stream=1&stdin=1&stdout=1&stderr=1&detachKeys=ctrl-%5D", http.StatusSwitchingProtocols)
	if failed != nil {
		return nil, failed
	}
	return typed{stream.(output)}, nil
}

type typed struct{ output }

func (t typed) Write(p []byte) (int, error) { return t.write(p) }

// Resize gives the container's terminal this size.
func (c *Client) Resize(ctx context.Context, id string, rows, columns uint16) error {
	if _, _, failed := c.byID(ctx, "resize", "POST", id, fmt.Sprintf("resize?h=%d&w=%d", rows, columns), http.StatusOK); failed != nil {
		return failed
	}
	return nil
}

// output hides the connection that it reads from, because that could also write.
type output struct {
	read  func([]byte) (int, error)
	write func([]byte) (int, error)
	close func() error
}

func (o output) Read(p []byte) (int, error) { return o.read(p) }
func (o output) Close() error               { return o.close() }

// Start starts the container with this exact ID, once. See the package comment for what success does not prove.
func (c *Client) Start(ctx context.Context, id string) error {
	if _, _, failed := c.byID(ctx, "start", "POST", id, "start", http.StatusNoContent); failed != nil {
		return failed
	}
	return nil
}
