package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A receipt of each kind is written as the contract says and accepted; each change to a valid one is refused.
func TestReceiptSchemaTakesOnlyAWholeReceipt(t *testing.T) {
	type rec = map[string]any
	st := casState(t.TempDir())
	_ = os.WriteFile(filepath.Join(st.Dir, "litestream.yml"), []byte("x"), 0o600)
	set := func(keys string, v any) func(rec) {
		return func(r rec) {
			k := strings.Split(keys, ".")
			for _, x := range k[:len(k)-1] {
				if r, _ = r[x].(rec); r == nil {
					t.Fatalf("no %s", keys)
				}
			}
			if r[k[len(k)-1]] = v; v == nil {
				delete(r, k[len(k)-1])
			}
		}
	}
	one := func(v ...string) []any { return []any{rec{"command_id": v[0], "result_sha256": v[1]}} }
	id, sum := "cmd_"+strings.Repeat("1", 32), strings.Repeat("1", 64)
	members := []member{{id, sum}, {id, strings.Repeat("2", 64)}}
	with := func(members []member, change func(rec)) []byte {
		return coordinationAt(t, st, 6, "00000000000000aa", func(r rec) {
			v, err := receipt(st, &position{6, 0xaa, strings.Repeat("b", 64)}, members)
			if err != nil {
				t.Fatal(err)
			}
			change(v)
			r["receipt"] = v
		})
	}
	// The two valid ones, literally. The configuration digest is the SHA-256 of "x".
	for want, m := range map[string][]member{
		`"first_sequence":106,"image_sha256":"%[1]s","kind":"FULL","last_sequence":106,"lineage":"%[2]s","members":[]`: nil,
		`"first_sequence":105,"image_sha256":"%[1]s","kind":"INCREMENTAL","last_sequence":106,"lineage":"%[2]s","members":[` +
			`{"command_id":"%[4]s","result_sha256":"%[5]s"},{"command_id":"%[4]s","result_sha256":"%[6]s"}]`: members,
	} {
		want = fmt.Sprintf(`"receipt":{`+want+`,"tools":{"configuration_sha256":"2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881",`+
			`"litestream_sha256":"%[3]s","reader":"github.com/superfly/ltx v`, strings.Repeat("b", 64), testLineage, litestreamSHA256, id, sum, strings.Repeat("2", 64))
		b := with(m, func(rec) {})
		if _, err := decodeCoordination(b); err != nil || !strings.Contains(string(b), want) || !strings.Contains(string(b), `"},"txid":"00000000000000aa"}`) {
			t.Errorf("%s: %v\nwant in it %s", b, err, want)
		}
	}
	cases := map[string]func(rec){
		"a FULL receipt with members": set("kind", "FULL"), "another kind": set("kind", "PARTIAL"), "no member": set("members", []any{}),
		"17 members": set("members", slices.Repeat(one(id, sum), 17)), "a malformed command": set("members", one(id+"0", sum)),
		"a malformed result": set("members", one(id, "x"+sum)), "a member with no result": set("members", []any{rec{"command_id": id}}),
		"a member with no command": set("members", []any{rec{"result_sha256": sum}}), "a member with another field": set("members", []any{rec{"command_id": id, "result_sha256": sum, "x": 1}}),
		"an unknown field": set("x", 1), "an unknown tool": set("tools.x", "y"), "first sequence zero": set("first_sequence", 0), "last sequence zero": set("last_sequence", 0),
		"a reader with no version": set("tools.reader", "ltx"), "a short lineage": set("lineage", "0"), "a short TXID": set("txid", "0"),
	}
	schemas, err := coordinationSchemas()
	if err != nil {
		t.Fatal(err)
	}
	contradicts := map[string]func(rec){ // well formed, but not of its own record
		"another lineage": set("lineage", strings.Repeat("f", 32)), "another TXID": set("txid", "00000000000000ab"), "another last sequence": func(r rec) { r["first_sequence"], r["last_sequence"] = 104, 105 },
		"fewer members than its range": set("first_sequence", 104), "more members than its range": set("first_sequence", 106),
	}
	for _, k := range strings.Fields("kind lineage txid first_sequence last_sequence members image_sha256 tools tools.litestream_sha256 tools.reader tools.configuration_sha256") {
		cases["no "+k] = set(k, nil)
		if strings.HasSuffix(k, "sha256") {
			cases["a malformed "+k] = set(k, sum+"0")
		}
	}
	if _, err := decodeCoordination(with(nil, set("first_sequence", 105))); err == nil {
		t.Error("a FULL receipt over two sequences was read")
	}
	if schemas.ValidateRecord(with(nil, set("kind", nil))) == nil {
		t.Error("a receipt with no kind and no members passes the schema")
	}
	for name, change := range cases {
		if schemas.ValidateRecord(with(members, change)) == nil {
			t.Errorf("a receipt with %s passes the schema", name)
		}
	}
	for name, change := range contradicts {
		b := with(members, change)
		if err := schemas.ValidateRecord(b); err != nil {
			t.Errorf("a receipt with %s is malformed: %v", name, err)
		}
		var r rec
		_ = json.Unmarshal(b, &r)
		if _, err := decodeCoordination(b); err == nil {
			t.Errorf("a receipt with %s was read", name)
		}
		if _, err := encodeCoordination(r); err == nil {
			t.Errorf("a receipt with %s was written", name)
		}
	}
}
