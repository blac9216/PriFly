package saved

import (
	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
)

// implementer is the role whose attempts state a size: no other one starts a Work Item's change.
const implementer = "implementer"

// Statement is attempt_report.1.json for a size statement, without what the writer adds.
type Statement struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Type          string `json:"report_type"`
	Attempt       ref    `json:"worker_attempt"`
	Message       struct {
		Digest string `json:"digest"`
		Size   int    `json:"size"`
	} `json:"message"`
	WorkItem ref `json:"work_item"`
	Size     struct {
		NetLines int64    `json:"net_lines"`
		Files    int64    `json:"files"`
		Read     []string `json:"read"`
	} `json:"size"`
}

func stated(r record, s *results.SizeStatement, digest string, length int) (one Statement) {
	one = Statement{Kind: "attempt_report", SchemaVersion: 1, ID: newID("rpt"), Revision: 1, Type: "SIZE_STATEMENT", Attempt: r.Attempt, WorkItem: ref{"work_item", s.WorkItem}}
	one.Message.Digest, one.Message.Size = digest, length
	one.Size.NetLines, one.Size.Files, one.Size.Read = s.NetLines, s.Files, s.Read
	return one
}

// fits says why a statement that the rules accept can't be saved, or "".
func fits(r record, s *results.SizeStatement) attempts.Reason {
	if r.Role != implementer {
		return attempts.NotAllowed
	} else if s.WorkItem != r.item {
		return attempts.Malformed
	}
	return ""
}
