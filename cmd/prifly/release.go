package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
)

// releaseRequest and releaseReply are what the owner's own door reads and writes. internal/owner describes them.
type releaseRequest struct {
	Operation  string      `json:"operation"`
	Command    string      `json:"command,omitempty"`
	Ask        *releaseAsk `json:"ask,omitempty"`
	Action     string      `json:"action,omitempty"`
	Digest     string      `json:"digest,omitempty"`
	Typed      string      `json:"typed,omitempty"`
	Initiative string      `json:"initiative,omitempty"`
	Question   any         `json:"question,omitempty"`
}

type releaseAsk struct {
	Package  string        `json:"package"`
	Phase    string        `json:"phase"`
	Budget   releaseBudget `json:"budget"`
	Replaces string        `json:"replaces,omitempty"`
}

type releaseBudget struct {
	Attempts int64 `json:"attempts"`
	Minutes  int64 `json:"worker_minutes"`
}

type releaseReply struct {
	Error       string `json:"error"`
	Disposition string `json:"disposition"`
	Refused     string `json:"refused"`
	Next        string `json:"next"`
	Action      string `json:"action"`
	Text        string `json:"text"`
	Digest      string `json:"digest"`
	Phrase      string `json:"phrase"`
	Release     string `json:"release"`
	Releases    []struct {
		ID, Phase, Package string
		Budget             releaseBudget
		Open               bool
	} `json:"releases"`
}

func newCommand() string {
	var b [16]byte
	rand.Read(b[:]) // never fails
	return "cmd_" + hex.EncodeToString(b[:])
}

// runRelease implements "release [--replace <release>] <socket> <package> <phase> <attempts> <worker-minutes>",
// "release confirm <socket> <action>" for what an open question asks, and "release list <socket> <initiative>".
// Exit 0: released or listed; 1: refused, or not confirmed; 2: usage error; 3: not known.
func runRelease(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 3 && args[0] == "list" {
		return listReleases(args[1], args[2], stdout, stderr)
	}
	if len(args) == 3 && args[0] == "confirm" {
		asked, code := askOwner(args[1], releaseRequest{Operation: "release.show", Action: args[2]}, stderr)
		if code != 0 {
			return code
		}
		return confirmRelease(args[1], asked, stdin, stdout, stderr)
	}
	replaces, given := "", args
	if len(args) == 7 && args[0] == "--replace" {
		replaces, args = args[1], args[2:]
	}
	var n [2]int64
	ok := len(args) == 5 && !strings.HasPrefix(args[0], "-")
	for i := range n {
		if ok {
			var err error
			n[i], err = strconv.ParseInt(args[3+i], 10, 64)
			ok = err == nil
		}
	}
	if !ok {
		fmt.Fprintf(stderr, "prifly: want release [--replace <release>] <socket> <package> <phase> <attempts> <worker-minutes> (got %s)\n\n%s", quoteArgs(given), usage)
		return 2
	}
	asked, code := askOwner(args[0], releaseRequest{Operation: "release.ask", Command: newCommand(), Ask: &releaseAsk{args[1], args[2], releaseBudget{n[0], n[1]}, replaces}}, stderr)
	if code != 0 {
		return code
	}
	return confirmRelease(args[0], asked, stdin, stdout, stderr)
}

// unsafe says whether a text could show the owner something else than it says.
func unsafe(text string) bool {
	return slices.ContainsFunc([]rune(text), func(c rune) bool { return c != '\n' && (c < ' ' || c > '~') })
}

// confirmRelease shows the owner what they were asked for, and releases it if they type its words.
func confirmRelease(socket string, asked releaseReply, stdin io.Reader, stdout, stderr io.Writer) int {
	if unsafe(asked.Text + asked.Phrase) {
		fmt.Fprintln(stderr, "prifly: what priflyd shows can't be shown safely, so nothing is released")
		return 1
	}
	fmt.Fprintf(stdout, "%s\nTo release exactly this, type: %s\n", asked.Text, asked.Phrase)
	typed, _ := bufio.NewReader(stdin).ReadString('\n')
	if typed = strings.TrimSpace(typed); typed != asked.Phrase || typed == "" {
		fmt.Fprintln(stdout, "result: not confirmed, so nothing is released")
		return 1
	}
	r, code := askOwner(socket, releaseRequest{Operation: "release.confirm", Command: newCommand(), Action: asked.Action, Digest: asked.Digest, Typed: typed}, stderr)
	if code == 0 {
		fmt.Fprintf(stdout, "result: released %s\n", bundle.Quote(r.Release))
	}
	return code
}

func listReleases(socket, initiative string, stdout, stderr io.Writer) int {
	r, code := askOwner(socket, releaseRequest{Operation: "release.list", Initiative: initiative}, stderr)
	if code != 0 {
		return code
	}
	for _, one := range r.Releases {
		state := "replaced"
		if one.Open {
			state = "open"
		}
		fmt.Fprintf(stdout, "%s %s %s package=%s attempts=%d worker_minutes=%d\n", bundle.Quote(one.ID), state, bundle.Quote(one.Phase), bundle.Quote(one.Package), one.Budget.Attempts, one.Budget.Minutes)
	}
	fmt.Fprintf(stdout, "result: %d releases\n", len(r.Releases))
	return 0
}

// askOwner asks once, and says why it was refused or that its outcome isn't known.
func askOwner(socket string, request releaseRequest, stderr io.Writer) (r releaseReply, code int) {
	r, err := ask[releaseReply](socket, request, importWait, replyLimit)
	switch {
	case err == nil && r.Refused != "" && r.Error == "" && (r.Disposition == "" || r.Disposition == "REJECTED"): // the door itself refuses without a disposition
		fmt.Fprintf(stderr, "prifly: refused: %s\nWhat helps: %s\n", bundle.Quote(r.Refused), bundle.Quote(r.Next))
		return r, 1
	case err != nil || r.Error != "" || r.Disposition != "RELEASED" && request.Operation != "release.show" && request.Operation != "status" && (request.Operation != "release.list" || r.Releases == nil): // these save nothing, and have no disposition
		now := "Nothing is released by this, and asking again at the owner's socket does no harm."
		if request.Operation == "release.confirm" {
			now = "\"prifly release list\" shows whether it is released. Asking again can't release it twice."
		}
		fmt.Fprintf(stderr, "prifly: no outcome is known: %s\n%s\n", bundle.Quote(cause(err, r.Error+r.Disposition)), now)
		return r, 3
	}
	return r, 0
}

func cause(err error, said string) string {
	if err != nil {
		return err.Error()
	}
	return said
}
