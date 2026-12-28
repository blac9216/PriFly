//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"errors"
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

// output hides the connection that it reads from, because that could also write.
type output struct {
	read  func([]byte) (int, error)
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
