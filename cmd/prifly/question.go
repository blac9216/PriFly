package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	"github.com/blac9216/PriFly/internal/bundle"
)

// questionWords is what the owner says about a question. internal/owner describes it.
type questionWords struct {
	Item     string          `json:"item,omitempty"`
	Revision int64           `json:"revision,omitempty"`
	Reply    string          `json:"reply,omitempty"`
	Parts    json.RawMessage `json:"parts,omitempty"`
}

// runQuestion implements the "attention" commands of the usage text. Exit 0: recorded; 1: refused; 2: usage
// error; 3: not known.
func runQuestion(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	words := map[string]int{"not-clear": 5, "end": 5, "reword": 4, "allow": 4, "cancel": 3, "observe": 2}
	n, r := int64(0), releaseRequest{}
	ok := len(args) > 0 && words[args[0]] == len(args)
	if ok && len(args) > 3 {
		var err error
		n, err = strconv.ParseInt(args[3], 10, 64)
		ok = err == nil
	}
	if !ok {
		fmt.Fprintf(stderr, "prifly: want attention not-clear, end, reword, allow, cancel or observe with its arguments (got %s)\n\n%s", quoteArgs(args), usage)
		return 2
	}
	switch args[0] {
	case "not-clear":
		r.Operation, r.Question = "attention.not_clear", questionWords{Item: args[2], Revision: n, Reply: args[4]}
	case "end":
		r.Operation, r.Question = "attention.end", questionWords{Item: args[2], Revision: n, Reply: args[4]}
	case "allow":
		r.Operation, r.Question = "attention.allow", questionWords{Item: args[2], Revision: n}
	case "cancel":
		r.Operation = "command.cancel"
	default:
		b, err := io.ReadAll(io.LimitReader(stdin, replyLimit))
		if err != nil || !json.Valid(b) || !bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) {
			fmt.Fprintln(stderr, "prifly: want the parts as one JSON object on standard input")
			return 2
		}
		r.Operation, r.Question = "attention.observe", json.RawMessage(b)
		if args[0] == "reword" {
			r.Operation, r.Question = "attention.reword", questionWords{Item: args[2], Revision: n, Parts: b}
		}
	}
	id := newCommand()
	if args[0] == "cancel" {
		id = args[2]
	}
	if _, code := askOwner(args[1], releaseRequest{Operation: r.Operation, Command: id, Question: r.Question}, stderr); code != 0 {
		return code
	}
	fmt.Fprintf(stdout, "result: recorded, as %s\n", bundle.Quote(id))
	return 0
}
