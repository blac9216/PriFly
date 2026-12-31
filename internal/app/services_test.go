//go:build linux

package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

var ctx = context.Background()

// service says build, or fails while that is empty. "none" is a build without a commit.
type service struct {
	mu    sync.Mutex
	build string
	asked func()
}

func (s *service) set(build string) { s.mu.Lock(); s.build = build; s.mu.Unlock() }
func (s *service) About(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.asked != nil {
		s.asked()
	}
	if s.build == "" {
		return "", errors.New("no reply")
	}
	return strings.TrimPrefix(s.build, "none"), nil
}

func TestTheServicesAreOfTheControllersBuild(t *testing.T) {
	for _, c := range []struct{ launcher, panes, controller, why string }{
		{"v1", "v1", "v1", ""},
		{"v1", "", "v1", "the terminal server does not answer: no reply"},
		{"", "v1", "v1", "the launcher does not answer: no reply"},
		{"v0", "v1", "v1", `the launcher is "v0", and the controller "v1"`},
		{"v1", "v2", "v1", `the terminal server is "v2", and the controller "v1"`},
		{"", "v2", "v1", `the launcher does not answer: no reply; the terminal server is "v2", and the controller "v1"`},
		{"none", "v1", "v1", "the launcher wasn't told the commit that it was built from"},
		{"v1", "none", "v1", "the terminal server wasn't told the commit that it was built from"},
		{"none", "none", "", "the controller wasn't told the commit that it was built from; the launcher wasn't told the commit that it was built from; " +
			"the terminal server wasn't told the commit that it was built from"},
	} {
		if why := strings.Join((Services{&service{build: c.launcher}, &service{build: c.panes}, c.controller}).Missing(ctx), "; "); why != c.why {
			t.Errorf("%+v: %s", c, why)
		}
	}
}
