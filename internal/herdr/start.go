//go:build linux

package herdr

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Allowed is a program the caller lets Start run: its absolute path and one rule for each argument.
type Allowed struct {
	Path string
	Args []func(string) bool
}

func (a Allowed) check(argv []string) error {
	if !filepath.IsAbs(a.Path) || len(argv) != 1+len(a.Args) || argv[0] != a.Path {
		return fmt.Errorf("only %q, as an absolute path, with %d arguments is allowed", a.Path, len(a.Args))
	}
	for i, arg := range argv {
		// A NUL or invalid UTF-8 would not arrive as given. The error names no value: it may be private.
		if strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) || i > 0 && !a.Args[i-1](arg) {
			return fmt.Errorf("argument %d is not allowed", i)
		}
	}
	return nil
}

// Started is what HerdR said it started, and where. It does not say that the program still runs.
type Started struct {
	WorkspaceID, PaneID string
	Argv                []string
	Server              Process // the one that started it
}

// Start checks the server, then runs argv, exactly as given and with no shell, in the only pane of a new
// workspace, in directory /. It asks for no focus, but HerdR always focuses a server's first workspace.
// Each call is sent at most once; after an Unknown outcome the caller must not start the same work again.
// label is for people: two workspaces can share one, so nothing may look a start up by it.
//
// The program inherits the server's environment, which names the control socket. It must not pass that on.
func (c *Client) Start(ctx context.Context, allowed Allowed, argv []string, label string) (Started, error) {
	if err := allowed.check(argv); err != nil {
		return Started{}, &Error{Call: "allowlist", Outcome: Refused, Err: err}
	}
	if _, e := c.ping(ctx); e != nil {
		return Started{}, e
	}
	var created struct {
		Tab struct {
			ID        string `json:"tab_id"`
			Workspace string `json:"workspace_id"`
		}
	}
	_, e := c.call(ctx, "workspace.create", object{"cwd": "/", "focus": false, "label": label}, &created, func() bool {
		return created.Tab.ID != "" && created.Tab.Workspace != ""
	})
	if e != nil {
		e.ShellMayRemain = e.Outcome == Unknown
		return Started{}, e
	}
	// A layout applied to the workspace's only tab replaces the shell HerdR put there. HerdR refuses a tab and
	// a workspace together. Its reply repeats the command it ran.
	var applied struct {
		Layout struct {
			Workspace string `json:"workspace_id"`
			Root      struct {
				Pane    string `json:"pane_id"`
				Command []string
			}
		}
	}
	id, got := created.Tab.Workspace, &applied.Layout
	params := object{"focus": false, "root": object{"type": "pane", "command": argv, "cwd": "/"}, "tab_id": created.Tab.ID}
	server, e := c.call(ctx, "layout.apply", params, &applied, func() bool {
		return got.Workspace == id && got.Root.Pane != "" && slices.Equal(got.Root.Command, argv)
	})
	if e != nil {
		e.WorkspaceID, e.ShellMayRemain = id, true
		return Started{}, e
	}
	return Started{id, got.Root.Pane, got.Root.Command, server}, nil
}

// ping succeeds only if the pinned version answers, and says which process did.
func (c *Client) ping(ctx context.Context) (Process, *Error) {
	var pong struct {
		Version  string
		Protocol int
	}
	return c.call(ctx, "ping", object{}, &pong, func() bool { return pong.Version == Version && pong.Protocol == Protocol })
}
