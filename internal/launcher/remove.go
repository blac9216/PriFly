//go:build linux

package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"
)

const (
	grace  = 10 // seconds that a container gets to end by itself
	proof  = 30 * time.Second
	closer = 100 * time.Millisecond // between two looks whether it is gone
)

// Withdraw makes sure that no permit for this container allows a start any more, also not one that is granted later.
func (p Permits) Withdraw(attempt, id string) error {
	_, err := p.save(id+".used", attempt)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

// gone says whether the engine answered that there is no such container. No other error proves that.
func gone(err error) bool {
	e, ok := err.(*Error)
	return ok && e.Status == http.StatusNotFound
}

// Remove stops and removes the container with this exact ID, and returns without an error once the engine says that
// there is none. A start of it that comes later can't run anything then. It may be repeated: an ID is never used again.
func (c *Client) Remove(ctx context.Context, id string) error {
	_, _, failed := c.byID(ctx, "remove", "POST", id, fmt.Sprintf("stop?t=%d", grace), http.StatusNoContent)
	if failed != nil && failed.Outcome == Refused && failed.Status == 0 {
		return failed // nothing was sent
	}
	ctx, cancel := context.WithTimeout(ctx, c.proof)
	defer cancel()
	c.send(ctx, "remove", "DELETE", "/containers/"+id+"?force=1", nil, http.StatusNoContent) // what counts is what the engine says next
	for {
		_, err := c.Inspect(ctx, id)
		if gone(err) {
			return nil
		}
		select {
		case <-ctx.Done():
			return &Error{Call: "remove", Outcome: Unknown, ID: id, Err: errors.Join(errors.New("nothing proves that it is gone"), err)}
		case <-time.After(closer):
		}
	}
}

// remove removes a container only if it is this attempt's.
func (s *Service) remove(ctx context.Context, attempt, id string) error {
	c, err := s.Engine.Inspect(ctx, id)
	if gone(err) {
		return nil
	} else if err == nil && (attempt == "" || c.Label(AttemptLabel) != attempt) {
		err = errors.New("it is another attempt's")
	}
	if err == nil {
		err = s.Permits.Withdraw(attempt, id)
	}
	if err != nil {
		return &Error{Call: "remove", Outcome: Refused, ID: id, Err: err}
	}
	return s.Engine.Remove(ctx, id)
}
