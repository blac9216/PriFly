package main

import (
	"fmt"
	"path/filepath"
	"runtime/debug"
)

// The coordination record's verification receipt (ADR-0033), and the verifier image it starts from.

// position is a published or proven frontier: the runner's sequence, the replica position and the image's digest.
type position struct {
	Seq    int64
	TXID   uint64
	SHA256 string
}

// member is one committed command of the group: its command ID and its result's content digest.
type member struct {
	Command string `json:"command_id"`
	Result  string `json:"result_sha256"`
}

func (st *runState) imagePath() string { return filepath.Join(st.Dir, "image.db") }

// receipt is the verification receipt of a position: FULL for the fixture's, which has no members, and
// INCREMENTAL for a group's.
func receipt(st *runState, p *position, members []member) (map[string]any, error) {
	info, _ := debug.ReadBuildInfo()
	reader := ""
	for _, m := range info.Deps {
		if m.Path == "github.com/superfly/ltx" {
			reader = m.Path + " " + m.Version
		}
	}
	config, err := fileSHA256(filepath.Join(st.Dir, "litestream.yml"))
	r := map[string]any{"kind": "INCREMENTAL", "lineage": st.Lineage, "txid": fmt.Sprintf("%016x", p.TXID), "image_sha256": p.SHA256,
		"first_sequence": st.FixtureSeq + p.Seq - int64(len(members)) + 1, "last_sequence": st.FixtureSeq + p.Seq,
		"tools": map[string]any{"litestream_sha256": litestreamSHA256, "reader": reader, "configuration_sha256": config}}
	list := make([]any, len(members))
	for i, m := range members {
		list[i] = map[string]any{"command_id": m.Command, "result_sha256": m.Result}
	}
	if r["members"] = list; len(members) == 0 {
		r["kind"], r["first_sequence"] = "FULL", r["last_sequence"]
	}
	return r, err
}
