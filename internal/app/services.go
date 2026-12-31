//go:build linux

// Package app connects the controller's parts, and says what is missing. No program uses it until #75 is closed.
package app

import (
	"context"
	"fmt"
	"slices"
	"sync"
)

// Service is one of the two services that attempts need. It says what it was built from.
type Service interface {
	About(context.Context) (string, error)
}

// Services are both of them, and the build that they must be of.
type Services struct {
	Launcher Service
	Panes    Service
	Build    string // the controller's own: buildinfo's Exact
}

// Missing names each service that does not answer or is of another build. A build that wasn't told its commit is never the right one.
func (s Services) Missing(ctx context.Context) (out []string) {
	var all sync.WaitGroup
	services := []struct {
		name string
		Service
	}{{"the launcher", s.Launcher}, {"the terminal server", s.Panes}}
	if s.Build == "" {
		out = append(out, "the controller wasn't told the commit that it was built from")
	}
	found := make([]string, len(services))
	for i, of := range services {
		all.Go(func() {
			if build, err := of.About(ctx); err != nil {
				found[i] = fmt.Sprintf("%s does not answer: %v", of.name, err)
			} else if build == "" {
				found[i] = of.name + " wasn't told the commit that it was built from"
			} else if build != s.Build {
				found[i] = fmt.Sprintf("%s is %q, and the controller %q", of.name, build, s.Build)
			}
		})
	}
	all.Wait()
	return append(out, slices.DeleteFunc(found, func(s string) bool { return s == "" })...)
}
