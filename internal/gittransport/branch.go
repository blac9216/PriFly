//go:build linux

package gittransport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// Branches is the operation profile that publishes candidate branches.
var Branches = providerops.ProfileID{Name: "github.candidate_branch", Version: 1}

// Push is an obligation's payload: exactly one change of one branch.
type Push struct {
	Branch string    `json:"branch"`
	Commit string    `json:"commit"`
	Before string    `json:"before"`      // what the branch must hold when the change arrives, or "" if it must not exist
	Pack   int64     `json:"pack"`        // about how many bytes it sends, or 0 if nobody knows
	At     time.Time `json:"at,omitzero"` // of a checkpoint: when the attempt's files were copied
}

// A Work Item has one branch, and it is never the target of a pull request (PF-GIT-01).
var workItem = regexp.MustCompile(`^wi_[0-9a-f]{32}$`)

// Scope is the conflict scope of a Work Item's branch.
func Scope(remote, item string) string { return remote + " " + Branch(item) }

// Branch is the name of a Work Item's branch.
func Branch(item string) string { return "prifly/" + item }

// Why a commit was withdrawn before it was armed, if it didn't pass the checks.
const (
	NotTaken   = "the commit is refused: "
	NotChecked = "the commit couldn't be checked: "
)

// Publish takes a commit from a Worker's tree and prepares its publication as the Work Item's branch. source is the
// record that authorizes it. The Broker sends it. If the commit isn't taken, that is saved, and an error.
func (h *Hub) Publish(ctx context.Context, b *providerops.Book, cmd store.Command, identity, item string, source store.Ref, tree string, k Candidate) (id string, err error) {
	if !workItem.MatchString(item) {
		return "", fmt.Errorf("%q is no Work Item", item)
	}
	pack, bad := h.Take(ctx, tree, k)
	branch := Branch(item)
	payload, err := json.Marshal(Push{branch, k.Commit, k.Before, pack, k.At.UTC()})
	if err != nil {
		return "", err
	}
	id, err = b.Prepare(ctx, cmd, providerops.Operation{Profile: Branches, Identity: identity, Target: h.Remote, Conflict: Scope(h.Remote, item), Source: source, Payload: string(payload)})
	if bad == nil || err != nil {
		return id, errors.Join(bad, err)
	}
	why, refusal := NotChecked, errors.Is(bad, ErrRefused)
	if refusal {
		why = NotTaken
	}
	if told, _ := Told(ctx, h.Text, bad.Error()); told != bad.Error() {
		if bad = errors.New(told); refusal {
			bad = refused("%s", told)
		}
	}
	return "", errors.Join(bad, b.Withdraw(ctx, id, strings.ToValidUTF8(why+bad.Error(), "\ufffd")))
}

// Told is what may be saved and logged of a reason. It can name a file, whose name a Worker chose and nothing has read yet. text
// is a Copy's Text. If that can't look, the error says why, and so does the answer.
func Told(ctx context.Context, text func(context.Context, string) error, reason string) (string, error) {
	err := text(ctx, reason)
	if errors.Is(err, ErrRefused) {
		return "the reason itself looks like a secret, such as a file's name", nil
	} else if err != nil {
		err = fmt.Errorf("nobody could look for secrets in the reason, so it isn't told: %w", err)
		return err.Error(), err
	}
	return reason, nil
}

// Pushed is what an obligation of this profile publishes.
func Pushed(o providerops.Obligation) (p Push, err error) {
	return p, json.Unmarshal([]byte(o.Payload), &p)
}

// ErrRoom says that a push would take more than all of them may send together. Only the owner can give more, by a release.
var ErrRoom = errors.New("there is no room left for this push")

const allPushes = 1 << 30 // bytes: C4

// room says whether all pushes that count, with those that are only prepared, are within the limit.
func (h *Hub) room(ctx context.Context, v *store.View) error {
	since, err := h.Since(ctx, v)
	if err != nil {
		return err
	}
	sum, known, err := v.Pushes(ctx, Branches.Name, h.Remote, since)
	if err == nil && (!known || sum > allPushes) {
		err = fmt.Errorf("%w: %d MiB of %d, and every size is known: %t", ErrRoom, sum>>20, allPushes>>20, known)
	}
	return err
}

// what reads an obligation, and refuses one that is not for this repository.
func (h *Hub) what(o providerops.Obligation) (p Push, err error) {
	p, err = Pushed(o)
	item, ours := strings.CutPrefix(p.Branch, "prifly/")
	if err == nil && (o.Target != h.Remote || !ours || !workItem.MatchString(item) || !commitID.MatchString(p.Commit) || p.Before != "" && !commitID.MatchString(p.Before)) {
		err = errors.New("it is not a change of a candidate branch here")
	}
	return p, err
}

// Allowed is part of providerops.Profile.
func (h *Hub) Allowed(ctx context.Context, v *store.View, o providerops.Obligation) error {
	p, err := h.what(o)
	if err == nil {
		_, err = ask(ctx, h.Dir, "cat-file", "-e", "refs/taken/"+p.Commit+"^{commit}") // it passed the checks
	}
	if err == nil {
		err = h.room(ctx, v)
	}
	return err
}

// second is how long a refusal waits for another copy of the same push, before the branch is read once more. GitHub names no
// limit for a push. One that takes longer still overwrites nothing. A branch that holds something else by then needs no wait,
// because the push names what it must hold.
const second = time.Minute

// unsent is how a refusal begins that comes from Git here, before it sends anything.
const unsent = `the branch was not changed: "[rejected]`

// Send is part of providerops.Profile.
func (h *Hub) Send(ctx context.Context, o providerops.Obligation) providerops.Outcome {
	p, err := h.what(o)
	if err != nil {
		return providerops.Outcome{Evidence: "nothing was sent: " + err.Error()}
	}
	no, failed := h.push(ctx, p)
	if no != "" { // something on the way may have sent it twice. Then this is the answer to the second
		at, err := h.at(ctx, p.Branch)
		if err == nil && at == p.Before && !strings.HasPrefix(no, unsent) { // the first may still be carried out
			if err = providerops.Later(ctx, second); err == nil {
				at, err = h.at(ctx, p.Branch)
			}
		}
		if err == nil && at != p.Commit {
			return providerops.Outcome{Evidence: no}
		}
		failed = errors.Join(failed, err)
	}
	return h.found(ctx, p, failed)
}

// Look is part of providerops.Profile. If the branch still holds what it held before, the first request may be lost or
// still on its way. Then the same one is sent again: whichever arrives first changes the branch, and the provider refuses
// the other, because each names what the branch must hold.
func (h *Hub) Look(ctx context.Context, o providerops.Obligation) providerops.Outcome {
	p, err := h.what(o)
	if err != nil {
		return providerops.Outcome{Why: err.Error()}
	}
	if at, err := h.at(ctx, p.Branch); err != nil {
		return providerops.Outcome{Why: err.Error()}
	} else if at == p.Before {
		_, err := h.push(ctx, p) // a refusal of this one doesn't prove what became of the first
		return h.found(ctx, p, err)
	}
	return h.found(ctx, p, nil)
}

// found proves a push by what the branch holds.
func (h *Hub) found(ctx context.Context, p Push, failed error) providerops.Outcome {
	at, err := h.at(ctx, p.Branch)
	if err == nil && at == p.Commit {
		return providerops.Outcome{Done: true, Evidence: p.Branch + " holds " + at}
	}
	return providerops.Outcome{Why: fmt.Sprintf("%s holds %q: %v", p.Branch, at, errors.Join(failed, err))}
}

// push sends the change once. no says why it certainly changed nothing.
func (h *Hub) push(ctx context.Context, p Push) (no string, err error) {
	ref := "refs/heads/" + p.Branch
	var out strings.Builder
	err = h.git(ctx, &out, "push", "--porcelain", "--no-verify", "--no-signed", "--recurse-submodules=no",
		"--force-with-lease="+ref+":"+p.Before, "--", h.Remote, p.Commit+":"+ref)
	for line := range strings.Lines(out.String()) {
		if why, ok := strings.CutPrefix(line, "!\t"+p.Commit+":"+ref+"\t"); ok && (strings.HasPrefix(why, "[rejected]") || strings.HasPrefix(why, "[remote rejected]")) {
			return fmt.Sprintf("the branch was not changed: %.200q", strings.TrimSpace(why)), err
		}
	}
	return "", err
}

var _ providerops.Profile = (*Hub)(nil)
