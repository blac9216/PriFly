package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/bundle"
)

// families are the commands that read published state, and the kind of record that each reads.
var families = map[string]string{"work": "work_item", "attempt": "worker_attempt", "attention": "attention_item", "validation": "validation_target"}

// queryAsk, queryReply and what they hold are what priflyd's door reads and writes. internal/query describes them.
type queryAsk struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"`
	State string `json:"state,omitempty"`
	After string `json:"after,omitempty"`
}

type queryReply struct {
	Error, Refused string
	Findings       []string // the door itself refuses, such as another user
	Answer         json.RawMessage
}

type queryAnswer struct {
	Record struct {
		State, Answer string
		Parts         map[string]queryPart
		Action        struct {
			Action         queryRef
			Digest, Option string
		} `json:"owner_action"`
	}
	Sequence   int64 `json:"published_sequence"`
	Generation int64
	Rows       []queryRow
	Next       string
	Links      []struct {
		Relation string
		Total    int
		Rows     []queryRow
	}
}

type queryRow struct {
	Kind, ID, State, What, Source, Urgency string
	Revision                               int64
	Reason                                 []string
	Scope, Evidence                        []queryRef
	Raised                                 string `json:"first_raised_at"`
	Age                                    int64  `json:"age_seconds"`
}

// parts are those of a question, in the order in which they are read.
var parts = []string{"needed", "background", "what_happened", "why_it_matters", "options", "cost"}

type queryPart struct {
	Author struct {
		Template, Producer string
		Sender             queryRef
	}
	Text, Facts      string
	Offered, Options []struct{ Option, Consequence, Cost, Undo string }
	Recommendation   struct{ Option, Reason string }
}

type queryRef struct {
	Kind, ID, Digest string
	Revision         int64
}

// runQuery implements "<family> list" and "<family> show" of the usage text. Exit 0: shown, also when a list is
// empty; 1: there is no such record, or the list has to start again; 2: usage error; 3: no answer.
func runQuery(args []string, stdout, stderr io.Writer) int {
	want, rest, asJSON := queryAsk{Kind: families[args[0]]}, args[1:], false
	list := len(rest) > 0 && rest[0] == "list"
	ok := list || len(rest) > 0 && rest[0] == "show"
	for rest = rest[min(1, len(rest)):]; ok && len(rest) > 0 && strings.HasPrefix(rest[0], "--"); {
		switch {
		case rest[0] == "--json":
			asJSON, rest = true, rest[1:]
		case list && len(rest) > 1 && rest[0] == "--state":
			want.State, rest = rest[1], rest[2:]
		case list && len(rest) > 1 && rest[0] == "--after":
			want.After, rest = rest[1], rest[2:]
		default:
			ok = false
		}
	}
	if ok = ok && len(rest) > 0 && (len(rest) == 1) == list && len(rest) < 3 && rest[len(rest)-1] != ""; !ok {
		fmt.Fprintf(stderr, "prifly: want list or show with its arguments (got %s)\n\n%s", quoteArgs(args), usage)
		return 2
	}
	if !list {
		want.ID = rest[1]
	}
	r, err := ask[queryReply](rest[0], map[string]any{"operation": "query", "query": want}, importWait, replyLimit)
	var a queryAnswer
	if err == nil && r.Error+strings.Join(r.Findings, "") != "" {
		err = errors.New(r.Error + strings.Join(r.Findings, "; "))
	} else if err == nil && r.Refused == "" {
		err = json.Unmarshal(r.Answer, &a)
	}
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "prifly: no answer: %s\n", bundle.Quote(err.Error()))
		return 3
	case r.Refused != "":
		fmt.Fprintf(stderr, "prifly: %s\n", bundle.Quote(r.Refused))
		return 1
	case asJSON:
		fmt.Fprintln(stdout, ascii(r.Answer))
		return 0
	}
	for _, one := range a.Rows {
		showRow(one, stdout, "")
	}
	if want.Kind == "attention_item" && !list {
		showQuestion(a, stdout)
	}
	for _, l := range a.Links {
		fmt.Fprintf(stdout, "%s: the last %d of %d\n", bundle.Quote(l.Relation), len(l.Rows), l.Total)
		for _, one := range l.Rows {
			showRow(one, stdout, "  ")
		}
	}
	fmt.Fprintf(stdout, "result: %d shown, as published at sequence=%d generation=%d\n", len(a.Rows), a.Sequence, a.Generation)
	if a.Next != "" {
		fmt.Fprintf(stdout, "There is more: go on with --after %s\n", bundle.Quote(a.Next))
	}
	return 0
}

// showRow prints one record in lines that begin with in, with every word of it quoted.
func showRow(r queryRow, stdout io.Writer, in string) {
	fmt.Fprintf(stdout, "%s%s revision=%d state=%s: %s\n", in, bundle.Quote(r.ID), r.Revision, bundle.Quote(r.State), bundle.Quote(r.What))
	if r.Raised != "" {
		fmt.Fprintf(stdout, "%s  source=%s urgency=%s since=%s for=%s\n", in, bundle.Quote(r.Source), bundle.Quote(r.Urgency), bundle.Quote(r.Raised), time.Duration(r.Age)*time.Second)
	}
	for _, why := range r.Reason {
		fmt.Fprintf(stdout, "%s  why: %s\n", in, bundle.Quote(why))
	}
	for i, one := range append(r.Scope, r.Evidence...) {
		how := "about"
		if i >= len(r.Scope) {
			how = "evidence"
		}
		fmt.Fprintf(stdout, "%s  %s: %s %s revision=%d\n", in, how, bundle.Quote(one.Kind), bundle.Quote(one.ID+one.Digest), one.Revision)
	}
}

// showQuestion prints an item's parts, each with its author, and says which are missing. An item that asks for no answer
// has only the three that say what happened. The last line has what the confirmation of an open question has to name.
func showQuestion(a queryAnswer, stdout io.Writer) {
	for _, name := range parts {
		p, is := a.Record.Parts[name]
		if !is {
			if a.Record.Answer == "NONE" && (name == "needed" || name == "options" || name == "cost") {
				continue
			}
			fmt.Fprintf(stdout, "  %s: missing\n", name)
			continue
		}
		text := p.Text + p.Facts
		if text != "" {
			text = ": " + bundle.Quote(text)
		}
		fmt.Fprintf(stdout, "  %s, by %s%s\n", name, bundle.Quote(p.Author.Template+p.Author.Producer+p.Author.Sender.ID), text)
		for _, o := range append(p.Offered, p.Options...) {
			fmt.Fprintf(stdout, "    %s: %s\n", bundle.Quote(o.Option), bundle.Quote(o.Consequence+o.Cost))
			if o.Undo != "" {
				fmt.Fprintf(stdout, "      undo: %s\n", bundle.Quote(o.Undo))
			}
		}
		if p.Recommendation.Option != "" {
			fmt.Fprintf(stdout, "    recommended: %s, because %s\n", bundle.Quote(p.Recommendation.Option), bundle.Quote(p.Recommendation.Reason))
		}
	}
	if to := a.Record.Action; to.Action.ID != "" && a.Record.State == "OPEN" {
		fmt.Fprintf(stdout, "  can be confirmed: %s, action=%s digest=%s\n", bundle.Quote(to.Option), bundle.Quote(to.Action.ID), bundle.Quote(to.Digest))
	}
}

// ascii writes JSON in ASCII alone, so that a terminal shows nothing else than it says.
func ascii(raw []byte) string {
	var out []byte
	four := func(c rune) { out = append(out, "\\u"+strconv.FormatInt(0x10000+int64(c), 16)[1:]...) }
	for _, c := range string(raw) {
		switch {
		case c <= '~':
			out = append(out, byte(c))
		case c < 0x10000:
			four(c)
		default:
			four(0xd800 + (c-0x10000)>>10)
			four(0xdc00 + c&0x3ff)
		}
	}
	return string(out)
}
