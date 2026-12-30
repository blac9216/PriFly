package results

import (
	"encoding/json"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/blac9216/PriFly/internal/attempts"
)

// A Worker that can't go on says why in one of three reports. A report is the Worker's own
// words. It ends nothing, dispatches nothing, and is never evidence that a job succeeded.

// Source names something a report is about, with its revision, commit or digest.
type Source struct {
	Name     string `json:"name"`
	Revision string `json:"revision"` // "UNKNOWN" if the Worker was given none
}

// ContextRequest asks Factory for a fact, as schemas/worker/context_request.1.json defines.
type ContextRequest struct {
	SchemaVersion int      `json:"schema_version"`
	Question      string   `json:"question"`
	Inspected     []Source `json:"inspected"`
	Needed        Source   `json:"needed"`
	Affected      string   `json:"affected"`
}

// Blocker says what stops the Worker, as schemas/worker/blocker.1.json defines.
type Blocker struct {
	SchemaVersion int    `json:"schema_version"`
	Blocked       string `json:"blocked"`
	Causes        []struct {
		Sort    string `json:"sort"`
		Problem string `json:"problem"`
		Source  Source `json:"source"`
	} `json:"causes"`
	Tried      []string `json:"tried"`
	StillValid []string `json:"still_valid"`
}

// ContractError names a broken part of the job context, as
// schemas/worker/contract_error.1.json defines.
type ContractError struct {
	SchemaVersion int    `json:"schema_version"`
	Part          string `json:"part"`
	Problem       string `json:"problem"`
	Found         string `json:"found,omitempty"`
}

// SizeStatement says how large the change will be, as schemas/worker/size_statement.1.json defines.
type SizeStatement struct {
	WorkItem string   `json:"work_item"`
	NetLines int64    `json:"net_lines"`
	Files    int64    `json:"files"`
	Read     []string `json:"read"`
}

var (
	sizeStatementSchema  = load("size_statement.1.json")
	contextRequestSchema = load("context_request.1.json")
	blockerSchema        = load("blocker.1.json")
	contractErrorSchema  = load("contract_error.1.json")
)

// ParseReport reads the body of m, a message that attempts.Decide accepted, as the report
// its kind names: a ContextRequest, a Blocker or a ContractError. It needs no Promise and
// no Registry, so it works when the rest of the job context is broken. Every error is a
// Refusal.
func ParseReport(m attempts.Message) (any, error) {
	switch m.Kind {
	case attempts.ContextRequest:
		return report[ContextRequest](m, contextRequestSchema)
	case attempts.Blocker:
		return report[Blocker](m, blockerSchema)
	case attempts.ContractError:
		return report[ContractError](m, contractErrorSchema)
	}
	return nil, NotReport
}

func report[T any](m attempts.Message, s *jsonschema.Schema) (any, error) {
	r, err := read[T](m.Body, s)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// ParseSize reads the size statement in the body of m, a message that attempts.Decide accepted. It
// is nil if m has none. The error is Malformed if m has a size_statement member and isn't one.
func ParseSize(m attempts.Message) (*SizeStatement, error) {
	var body map[string]json.RawMessage
	if m.Kind != attempts.Progress || json.Unmarshal(m.Body, &body) != nil || body["size_statement"] == nil {
		return nil, nil
	}
	b, err := read[struct {
		Size SizeStatement `json:"size_statement"`
	}](m.Body, sizeStatementSchema)
	if err != nil {
		return nil, err
	}
	return &b.Size, nil
}

// ParseSaved reads the body of m, a message that attempts.Decide accepted, if it is a report that is saved: a *Blocker or a
// *SizeStatement. It is nil for every other message. what names the format that a body breaks.
func ParseSaved(m attempts.Message) (r any, what attempts.Reason, err error) {
	if m.Kind == attempts.Blocker {
		r, err := ParseReport(m)
		return r, "blocker", err
	} else if size, err := ParseSize(m); size != nil || err != nil {
		return size, "size_statement", err
	}
	return nil, "", nil
}
