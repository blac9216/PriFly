//go:build linux

// Command prifly-worker sends a Worker's messages to PriFly, from inside its attempt.
//
//	prifly-worker [flags] send result|progress|context_request|blocker|contract_error BODY.json
//	prifly-worker [flags] status COMMAND_ID
//	prifly-worker -candidate COMMIT | -writes code DIR HOME
//	prifly-worker -candidate COMMIT | -writes start claude-code|codex-cli MODEL EFFORT DIR
//
// "start" is what an attempt's container runs: it becomes the harness, signed in, with its first instructions and the lookup tools.
//
// "code" is a harness's MCP server on stdin and stdout. It needs no credentials and sends PriFly nothing: it lets a Worker look
// up the Go code in DIR, a Reviewer its candidate alone, and an Implementer with the tools that write. HOME is a new private
// folder outside DIR.
//
// The others print the answer as one line of JSON. The same message gets the same command ID each time it
// is sent, so after a lost or unresolved answer the Worker runs the same command again.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf16"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/codeintel"
)

// The exit codes. After failed, unresolved and notKnown the same command is run again.
const (
	released   = 0
	failed     = 1 // the message may have arrived, or not; or looking up code ended with an error
	rejected   = 3
	unresolved = 4
	notKnown   = 5
	usage      = 64 // wrong use, and nothing is sent. Not 2, which a Go program that crashes gives too
	notSent    = 65 // nothing is sent now, for example because the body is not JSON or too large
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("prifly-worker", flag.ContinueOnError)
	f.SetOutput(stderr)
	socket := f.String("socket", given+"/socket", "the attempt's socket")
	file := f.String("credentials", given+"/credentials", "the attempt's credentials")
	kept := f.String("kept", filepath.Join(os.Getenv("HOME"), ".prifly-worker"), "the folder for messages sent")
	number := f.Int64("number", 0, "progress only: higher than the last one")
	status := f.String("status", "", "result only: completed or incomplete")
	candidate := f.String("candidate", "", "code and start: the one commit that may be looked at")
	writes := f.Bool("writes", false, "code and start: with the tools that write")
	wait := f.Duration("wait", 45*time.Second, "how long to wait for the answer. After that the outcome is unknown")
	if f.Parse(args) != nil {
		return usage
	}
	fail := func(code int, err error) int {
		fmt.Fprintf(stderr, "prifly-worker: %s\n", ascii([]byte(err.Error())))
		return code
	}
	if f.Arg(0) == "start" {
		if f.NArg() != 5 || *writes == (*candidate != "") {
			return fail(usage, errors.New("use start HARNESS MODEL EFFORT DIR, with either -candidate or -writes"))
		}
		return fail(failed, start(f.Arg(1), f.Arg(2), f.Arg(3), f.Arg(4), given, *candidate))
	}
	if f.Arg(0) == "code" {
		if f.NArg() != 3 || *writes == (*candidate != "") { // nobody gets the tools that write because something was left out
			return fail(usage, errors.New("use code DIR HOME, with either -candidate or -writes"))
		}
		if err := codeintel.Serve(context.Background(), codeintel.Tree{Dir: f.Arg(1), Home: f.Arg(2), Commit: *candidate, Writes: *writes}, os.Stdin, stdout, stderr); err != nil {
			return fail(failed, err)
		}
		return released
	}
	kind := attempts.Kind(f.Arg(1))
	asks := f.NArg() == 2 && f.Arg(0) == "status" && f.Arg(1) != ""
	if !asks && (f.NArg() != 3 || f.Arg(0) != "send" || !slices.Contains([]attempts.Kind{attempts.Result, attempts.Progress, attempts.ContextRequest, attempts.Blocker, attempts.ContractError}, kind) ||
		(kind == attempts.Progress) != (*number > 0) || (kind == attempts.Result) != (*status == "completed" || *status == "incomplete")) {
		return fail(usage, errors.New("use send KIND BODY.json, with -number for progress and -status for a result, or status COMMAND_ID"))
	}
	c, err := channel.ReadCredentials(*file)
	if err != nil {
		return fail(notSent, err)
	}
	q := channel.Request{Secret: c.Secret}
	if asks {
		q.Status = f.Arg(1)
	} else {
		body, err := os.ReadFile(f.Arg(2))
		if err != nil {
			return fail(notSent, err)
		}
		m := attempts.Message{SchemaVersion: attempts.SchemaVersion, Kind: kind, Identity: c.Identity, Number: *number, Status: *status, Body: body}
		if q.Message, err = keep(*kept, m); err != nil {
			return fail(notSent, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), *wait)
	defer cancel()
	r, err := channel.Ask(ctx, *socket, q)
	if err != nil {
		return fail(failed, fmt.Errorf("the outcome is unknown, run the same command again: %w", err))
	}
	b, _ := json.Marshal(r) // can't fail for these types
	fmt.Fprintf(stdout, "%s\n", ascii(b))
	if r.NotKnown {
		return notKnown
	}
	switch r.Outcome {
	case attempts.Released:
		return released
	case attempts.Rejected:
		return rejected
	case attempts.Unresolved:
		return unresolved
	}
	return failed
}

// keep returns the exact bytes to send for m. They are saved, with a new command ID, before they
// are sent for the first time. After that the same message always gives the same bytes.
func keep(dir string, m attempts.Message) ([]byte, error) {
	if !filepath.IsAbs(dir) { // without a HOME it would be in the tree
		return nil, fmt.Errorf("-kept %q is not an absolute path", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b, err := encode(m) // without a command ID
	if err != nil {
		return nil, errors.New("the body is not JSON")
	}
	sum := sha256.Sum256(b)
	path := filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
	if b, err := os.ReadFile(path); !errors.Is(err, os.ErrNotExist) {
		return b, err
	}
	m.CommandID = newID()
	if b, err = encode(m); err != nil {
		return nil, err
	}
	if len(b) > attempts.MaxMessageBytes {
		return nil, fmt.Errorf("the message has %d bytes, and at most %d are taken", len(b), attempts.MaxMessageBytes)
	}
	f, err := os.CreateTemp(dir, "new-") // mode 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	if err := os.Link(f.Name(), path); errors.Is(err, os.ErrExist) {
		return os.ReadFile(path) // the same message, sent at the same time
	} else if err != nil {
		return nil, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	return b, errors.Join(d.Sync(), d.Close())
}

// encode leaves <, > and & as they are: as escapes they would make a body six times as large.
func encode(m attempts.Message) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(m)
	return bytes.TrimSpace(b.Bytes()), err
}

func newID() string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return "cmd_" + hex.EncodeToString(v[:])
}

// ascii writes every other character as an escape, so that nothing the server sent can control
// the terminal. JSON stays the same JSON.
func ascii(b []byte) []byte {
	var out bytes.Buffer
	for _, r := range string(b) {
		if r >= ' ' && r <= '~' {
			out.WriteByte(byte(r))
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&out, "\\u%04x", u)
		}
	}
	return out.Bytes()
}
