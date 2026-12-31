package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/bundle"
)

// importRequest and importReply are what priflyd's door reads and writes. internal/api describes them.
type importRequest struct {
	Operation string            `json:"operation"`
	Command   string            `json:"command"`
	Files     map[string][]byte `json:"files"`
}

type importReply struct {
	Error       string   `json:"error"`
	Disposition string   `json:"disposition"`
	Sequence    int64    `json:"published_sequence"`
	Generation  int64    `json:"generation"`
	Package     string   `json:"package"`
	Producer    string   `json:"producer"`
	Unknown     string   `json:"unknown_producer"`
	Unsaved     []string `json:"unsaved"`
	Findings    []string `json:"findings"`
	Notices     []string `json:"notices"`
}

const (
	importWait = 2 * time.Minute // for the whole exchange. priflyd answers sooner, also when it knows no outcome
	replyLimit = 16 << 20        // bytes
)

// runImport implements "bundle import [--command <id>] <socket> <bundle-dir>". Exit 0: saved; 1: refused;
// 2: usage error; 3: not known, so ask again with the command's ID.
func runImport(args []string, stdout, stderr io.Writer) int {
	command := ""
	if len(args) == 4 && args[0] == "--command" && args[1] != "" {
		command, args = args[1], args[2:]
	}
	if len(args) != 2 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintf(stderr, "prifly: want bundle import [--command <id>] <socket> <bundle-dir> (got %s)\n\n%s", quoteArgs(args), usage)
		return 2
	}
	files, reason := bundle.Contents(args[1])
	if reason != "" {
		fmt.Fprintf(stderr, "prifly: %s\n", reason)
		return 1
	}
	if command == "" {
		var b [16]byte
		rand.Read(b[:]) // never fails
		command = "cmd_" + hex.EncodeToString(b[:])
		fmt.Fprintf(stderr, "prifly: this import is command %s\n", bundle.Quote(command)) // whoever interrupts it can still ask again
	}
	r, err := ask(args[0], importRequest{Operation: "bundle.import", Command: command, Files: files}, importWait, replyLimit)
	if err != nil || r.Error != "" || r.Disposition != "RELEASED" && r.Disposition != "REJECTED" && (r.Disposition != "" || len(r.Findings) == 0) { // the door itself refuses without a disposition
		why := r.Error
		if err != nil {
			why = err.Error()
		}
		fmt.Fprintf(stderr, "prifly: no outcome is known: %s\nTo ask again: %s\n", bundle.Quote(why+r.Disposition), again(command, args[0], args[1]))
		return 3
	}
	for _, list := range []struct {
		name  string
		lines []string
	}{{"finding", r.Findings}, {"notice", r.Notices}, {"checked, not saved", r.Unsaved}} {
		for _, line := range list.lines {
			fmt.Fprintf(stdout, "%s: %s\n", list.name, bundle.Quote(line))
		}
	}
	if r.Disposition != "RELEASED" {
		fmt.Fprintf(stdout, "result: refused command=%s (nothing of the plan is saved)\n", bundle.Quote(command))
		return 1
	}
	producer := bundle.Quote(r.Producer)
	if r.Producer == "" {
		producer = "unknown, " + bundle.Quote(r.Unknown)
	}
	fmt.Fprintf(stdout, "result: saved command=%s package=%s sequence=%d generation=%d producer=%s\n", bundle.Quote(command), bundle.Quote(r.Package), r.Sequence, r.Generation, producer)
	return 0
}

// again is what asks for the outcome of the same import, as a shell takes it. If it can't be shown as it is, it is only described.
func again(all ...string) string {
	line := "prifly bundle import --command"
	for _, one := range all {
		if strings.ContainsFunc(one, func(r rune) bool { return r < ' ' || r > '~' }) {
			return "use the same socket and folder, with --command " + bundle.Quote(all[0])
		}
		line += " '" + strings.ReplaceAll(one, "'", `'\''`) + "'"
	}
	return line
}

// ask sends one request to priflyd's socket and reads the reply, of at most limit bytes. It waits no longer than wait.
func ask(socket string, request importRequest, wait time.Duration, limit int64) (r importReply, err error) {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return r, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(wait))
	_ = json.NewEncoder(conn).Encode(request) // a door that refuses the caller answers without reading all of it
	if err := json.NewDecoder(io.LimitReader(conn, limit)).Decode(&r); err != nil {
		return r, errors.New("no answer: " + err.Error())
	}
	return r, nil
}
