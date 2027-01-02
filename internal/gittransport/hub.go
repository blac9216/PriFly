//go:build linux

package gittransport

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/blac9216/PriFly/internal/store"
)

// Hub is a copy together with the repository at the provider that it is a copy of.
type Hub struct {
	Copy
	Remote string                                // the repository's https address, with no user or password in it
	Token  func(context.Context) (string, error) // a credential for this repository alone
	// Since is the sequence of the last execution release in the whole Factory, or 0. Settled pushes from before it don't count.
	// The limit is for the pushes to Remote: PriFly has one repository, and a second would get a limit of its own.
	Since func(context.Context, *store.View) (int64, error)

	env []string // for tests
}

// git runs Git in the copy, and lets it talk to the provider. Git gets the credential in its environment, because others
// could read an argument. A redirect is not followed: the credential would go with it. Each request gets a connection of
// its own, because Git repeats one by itself if a connection that it uses again breaks.
func (h *Hub) git(ctx context.Context, out io.Writer, args ...string) error {
	token, err := h.Token(ctx)
	if err != nil {
		return fmt.Errorf("no credential: %w", err)
	}
	header := "http." + h.Remote + ".extraHeader"
	more := append([]string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_COUNT=5"}, h.env...)
	for i, set := range [][2]string{{"protocol.https.allow", "always"}, {"http.followRedirects", "false"}, {"http.version", "HTTP/1.1"}, {header, "Connection: close"},
		{header, "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))}} {
		more = append(more, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, set[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, set[1]))
	}
	return run(ctx, h.Dir, nil, out, more, args...)
}

// reading is held by the one read at a time: Git refuses to change a ref that another one has just changed.
var reading sync.Mutex

// Refresh takes what a branch of the provider holds now into the copy, and says which commit that is. It waits for any
// other read, and makes the copy if there is none yet. One that is there stays as it is: Git would lock its settings to
// write them anew, and that lock stays if Git is killed. A new one gets its place once it is whole.
func (h *Hub) Refresh(ctx context.Context, branch string) (commit string, err error) {
	reading.Lock()
	defer reading.Unlock()
	if _, err := os.Stat(h.Dir + "/HEAD"); err != nil {
		half := h.Dir + ".new" // and what is left of an earlier one
		if err = errors.Join(os.RemoveAll(half), empty(ctx, half)); err == nil {
			err = os.Rename(half, h.Dir)
		}
		if err != nil {
			return "", err
		}
	}
	ref := "refs/provider/" + branch
	if err := h.git(ctx, io.Discard, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", h.Remote, "+refs/heads/"+branch+":"+ref); err != nil {
		return "", err
	}
	return ask(ctx, h.Dir, "rev-parse", "--verify", ref+"^{commit}")
}

// at says which commit a branch of the provider holds now, or "" if there is no such branch.
func (h *Hub) at(ctx context.Context, branch string) (string, error) {
	var out strings.Builder
	if err := h.git(ctx, &out, "ls-remote", "--refs", "--", h.Remote, "refs/heads/"+branch); err != nil {
		return "", err
	}
	if out.Len() == 0 {
		return "", nil
	}
	commit, ref, _ := strings.Cut(strings.TrimSpace(out.String()), "\t")
	if ref != "refs/heads/"+branch || !commitID.MatchString(commit) {
		return "", fmt.Errorf("the provider answered %.100q", out.String())
	}
	return commit, nil
}
