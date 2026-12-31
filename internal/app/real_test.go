//go:build linux && engine

package app

import (
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/buildinfo"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
)

// This runs as the controller, with both sockets. tests/herdr/test-real.sh built it and the services with one commit.
func TestStackBuilds(t *testing.T) {
	s := Services{launcher.Launcher{Socket: "/run/launcher/s", User: 10002}, herdr.Remote{Socket: "/run/prifly-herdr/s", User: 10001}, buildinfo.Current().Exact()}
	if why := s.Missing(ctx); s.Build == "" || len(why) != 0 {
		t.Errorf("the same build %q: %q", s.Build, why)
	}
	s.Build = strings.Replace(s.Build, "commit=", "commit=another", 1)
	if why := s.Missing(ctx); len(why) != 2 || strings.Count(strings.Join(why, ""), "and the controller") != 2 {
		t.Errorf("another build: %q", why)
	}
}
