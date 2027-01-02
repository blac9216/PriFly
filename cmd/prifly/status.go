package main

import (
	"fmt"
	"io"
	"strings"
)

// runStatus implements "status <socket>". Exit 0: told; 1: refused; 2: usage error; 3: not known.
func runStatus(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintf(stderr, "prifly: want status with its socket (got %s)\n\n%s", quoteArgs(args), usage)
		return 2
	}
	r, code := askOwner(args[0], releaseRequest{Operation: "status"}, stderr)
	if code == 0 && strings.TrimSpace(r.Text) == "" {
		fmt.Fprintln(stderr, "prifly: there was no status in the answer: ask at the owner's socket")
		return 3
	} else if code == 0 && unsafe(r.Text) {
		fmt.Fprintln(stderr, "prifly: what priflyd says can't be shown safely")
		return 3
	} else if code == 0 {
		fmt.Fprintln(stdout, r.Text)
	}
	return code
}
