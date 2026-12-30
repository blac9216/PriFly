// Package attention records what the owner has to know or decide: one open item for each condition, whoever found
// it, with an author for each part of its question.
package attention

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

// Whoever sends a refused command gets one of these, and nothing is saved.
var (
	ErrAuthor = errors.New("a part must name its author, who can only be whoever this command's words come from")
	ErrOption = errors.New("the options don't agree")
	ErrBlank  = errors.New("a text is blank")
	ErrSource = errors.New("the open item of this condition is another's")
	ErrNoItem = errors.New("there is no such open item")
)

// Item is attention_item.1.json, without its provenance.
type Item struct {
	Kind          string          `json:"kind"`
	SchemaVersion int             `json:"schema_version"`
	ID            string          `json:"id"`
	Revision      int64           `json:"revision"`
	Source        string          `json:"source"`
	Author        Author          `json:"author"`
	Scope         []Ref           `json:"scope"`
	Urgency       string          `json:"urgency"`
	Condition     string          `json:"condition"`
	FirstRaisedAt time.Time       `json:"first_raised_at"`
	NextAction    string          `json:"next_action"`
	Deferral      json.RawMessage `json:"deferral,omitempty"`
	State         string          `json:"state"`
	Closed        *Closed         `json:"closed,omitempty"`  // when, and why
	Unclear       *Unclear        `json:"unclear,omitempty"` // until a rewording
	Answer        string          `json:"answer"`
	OwnerAction   *Action         `json:"owner_action,omitempty"`
	Parts         Parts           `json:"parts"`
}

type Closed struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// Unclear is the last reply that the question isn't clear, and who sent it: the owner, or Pilot for them.
type Unclear struct {
	By    Ref       `json:"by"`
	At    time.Time `json:"at"`
	Reply string    `json:"reply"`
}

// Ref names a record, and its exact revision unless that is 0.
type Ref struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision int64  `json:"revision,omitempty"`
}

// Author is a template of Factory's, the producer of a reviewed package, or an authenticated sender.
type Author struct {
	Template string `json:"template,omitempty"`
	Version  int64  `json:"version,omitempty"`
	Producer string `json:"producer,omitempty"`
	Sender   Ref    `json:"sender,omitzero"`
}

// Action is the option that can be confirmed, with its frozen Owner Action.
type Action struct {
	Action Ref    `json:"action"`
	Digest string `json:"digest"`
	Option string `json:"option"`
}

// Parts are the written parts of the question, by the names in layout.
type Parts map[string]Part

// Part is one part. What happened has Facts and Evidence, the options Offered and Recommendation, the cost Options,
// and every other part Text.
type Part struct {
	Author         Author   `json:"author"`
	Text           string   `json:"text,omitempty"`
	Facts          string   `json:"facts,omitempty"`
	Evidence       []Ref    `json:"evidence,omitzero"`
	Offered        []Option `json:"offered,omitempty"`
	Recommendation Option   `json:"recommendation,omitzero"`
	Options        []Option `json:"options,omitempty"`
}

// Option is an offered option with its Consequence, the recommended one with a Reason, or what one costs.
type Option struct {
	Option      string `json:"option"`
	Consequence string `json:"consequence,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Cost        string `json:"cost,omitempty"`
	Undo        string `json:"undo,omitempty"`
}

// layout is the parts that are written, in their order (PRD 8.7), and whether only a question has them.
var layout = []struct {
	name     string
	question bool
}{{"needed", true}, {"background", true}, {"what_happened", false}, {"why_it_matters", false}, {"options", true}, {"cost", true}}

// Missing names the parts that nobody has written, in their order. One that asks for nothing needs only two.
func (i Item) Missing() (out []string) {
	for _, l := range layout {
		if _, written := i.Parts[l.name]; !written && (i.Answer == "NEEDED" || !l.question) {
			out = append(out, l.name)
		}
	}
	return out
}

// blank finds a text of nothing but space in a record's JSON.
var blank = regexp.MustCompile(`:"([\p{Z}\x{85}]|\\[bfnrt]|\\u(000b|202[89]))*"`)

// record is the item as the store writes it.
func (i Item) record() (rec map[string]any, err error) {
	if err := i.agree(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(i)
	if blank.Match(b) {
		err = ErrBlank
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // the writer takes no floating point
	return rec, errors.Join(err, d.Decode(&rec))
}
