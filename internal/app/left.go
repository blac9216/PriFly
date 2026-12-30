//go:build linux

package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/gittransport"
)

// Left says what a Work Item's folder holds once an attempt gave it back (arms.Arms). path is where the folder is.
func Left(git interface {
	Unsaved(ctx context.Context, tree string) (commit string, more bool, err error)
	Text(ctx context.Context, text string) error
}, path func(item string) (string, error)) func(context.Context, string) saved.Left {
	return func(ctx context.Context, item string) saved.Left {
		at, err := path(item)
		if err == nil {
			var commit string
			var more bool
			if commit, more, err = git.Unsaved(ctx, filepath.Join(at, "tree")); err == nil {
				return saved.Left{Commit: commit, Uncommitted: &more}
			}
		}
		told, _ := gittransport.Told(ctx, git.Text, err.Error()) // a Worker chose what it says
		return saved.Left{Unread: fmt.Sprintf("%.300q", told)}
	}
}
