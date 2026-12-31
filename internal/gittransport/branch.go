//go:build linux

package gittransport

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// Branches is the operation profile that publishes candidate branches.
var Branches = providerops.ProfileID{Name: "github.candidate_branch", Version: 1}

// push is an obligation's payload: exactly one change of one branch.
type push struct {
	Branch string `json:"branch"`
	Commit string `json:"commit"`
	Before string `json:"before"` // what the branch must hold when the change arrives, or "" if it must not exist
	Pack   int64  `json:"pack"`   // about how many bytes it sends
}

// A Work Item has one branch, and it is never the target of a pull request (PF-GIT-01).
var workItem = regexp.MustCompile(`^wi_[0-9a-f]{32}$`)

// Publish takes a commit from a Worker's tree and prepares its publication as the Work Item's branch. source is the
// record that authorizes it. The Broker sends it.
func (h *Hub) Publish(ctx context.Context, b *providerops.Book, cmd store.Command, identity, item string, source store.Ref, tree string, k Candidate) (id string, err error) {
	if !workItem.MatchString(item) {
		return "", fmt.Errorf("%q is no Work Item", item)
	}
	pack, err := h.Take(ctx, tree, k)
	if err != nil {
		return "", err
	}
	branch := "prifly/" + item
	payload, err := json.Marshal(push{branch, k.Commit, k.Before, pack})
	if err != nil {
		return "", err
	}
	return b.Prepare(ctx, cmd, providerops.Operation{Profile: Branches, Identity: identity, Target: h.Remote, Conflict: h.Remote + " " + branch, Source: source, Payload: string(payload)})
}
