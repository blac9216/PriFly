//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/gittransport"
)

func TestWhatIsLeft(t *testing.T) {
	for _, c := range []struct {
		at, git error
		want    string
	}{{nil, nil, `{"commit":"c","uncommitted":true}`}, {os.ErrPermission, nil, `{"unread":"\"permission denied\""}`}, {nil, errors.New("a\x1b" + strings.Repeat("b", 999)), `{"unread":"\"a\\x1b` + strings.Repeat("b", 298) + `\""}`},
		{nil, errors.New("KEY.txt"), `{"unread":"\"the reason itself looks like a secret, such as a file's name\""}`},
		{nil, errors.New("SCAN b.txt"), `{"unread":"\"nobody could look for secrets in the reason, so it isn't told: invalid argument\""}`}} {
		got := Left(left{t, c.git}, func(item string) (string, error) { return "/work/" + item, c.at })(context.Background(), "wi")
		if b, _ := json.Marshal(got); string(b) != c.want {
			t.Errorf("%s, want %s", b, c.want)
		}
	}
}

type left struct {
	*testing.T
	err error
}

func (l left) Text(_ context.Context, text string) error {
	return map[string]error{"KEY.": gittransport.ErrRefused, "SCAN": os.ErrInvalid}[text[:min(4, len(text))]]
}

func (l left) Unsaved(_ context.Context, tree string) (string, bool, error) {
	if tree != "/work/wi/tree" {
		l.Error("it reads", tree)
	}
	return "c", true, l.err
}
