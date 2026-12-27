//go:build ignore

// Local evaluator of a Q13 publication trace: reads the procedure, the trace and the fixture.go beside the
// procedure, nothing else (go build -o BIN fixture.go; BIN PROCEDURE TRACE). It prints every latency and
// failure; a failure or timeout ranks as a failure and is never dropped. Exit 0: every run meets the fixed
// thresholds (feasibility evidence only, never a Q13 PASS); 1: one "REJECT <CODE> run <r> n <N>: <reason>"
// line per finding; 3: a trace with no finding misses a threshold; 2: usage error, unreadable or over-size
// file, or a procedure or trace outside this grammar (the input layer; semantic checks read only its result).
// Grammar. The procedure equals fixed below. Both files are valid UTF-8 JSON with no string escape
// that is a lone surrogate. The trace is lines split at "\n", one final "\n" optional; each line is
// one JSON object, with only JSON whitespace around it, no duplicate key and exactly the keys of its
// known event ev (keys below, exact case); a grant carrying a ticket is a renewal and carries the
// renewal keys; a plan line is one probe plan call's remote use. Every number is an unsigned integer
// literal in 0..2^53-1 (so -0 is refused); every string is non-empty, except that a published entry's
// reason is empty and a failed entry leaves its reason non-empty and may leave its result strings
// (results below) empty; outcome is published or failed. Line 1, and no other, is the trace header; an
// empty trace or a blank line is malformed.
// Semantics. Grants are in time order: the first a plain grant, every later one a renewal, a ticketed entry
// reserved inside the grant it renews, carrying a command's synced T, lineage and integrity when it published. A
// renewal may fail: it then opens no grant (t and deadline 0) and blocks the lane for the rest of the run, so no
// entry after it publishes, and it is a failure of an honest run, not a rejected trace.
// Lane clocks (ms, one clock, 0 = step not reached): ticket ≤ commitStart ≤ … ≤ casEnd ≤ ack. Commands
// and renewals share one lane in ticket order: each ticket is at or after the previous entry's ack; commands
// enter in schedule order; a renewal is a published command in the same sequence space (C3), so a published
// command n restores and CASes sequence n plus the renewals before it, and a renewal the sequence after the
// entry before it (the frontier never moves backwards, C3 step 2); a failed entry records no clock after its
// first 0; and no published step lasts over stepTimeoutS. No minimum step duration is set (no cited doc
// names one). Use: a ticketed entry records the reservation charged before its first step — bytes, writes and
// requests, each ≥1, within the ticket maxima — and the bytes, writes and requests it then used, each ≥1 when it
// published. A failure keeps the whole charge (already precharged finite tickets are resolved or charged fully
// unknown, P12b L76), so a failed ticketed entry records exactly its reservation, and is held to ≥1 apiece by
// that floor; an entry outside a ticket records neither use nor reservation. Grant lines are the
// control/recovery grants of #252 ruling 5714969372: each lasts at most grant.ms and has its own P12b control
// maxima, never reused or refilled (item 2); a ticket, or a plan call at its clock t, is charged to the last
// grant live at that clock. The fixture step is a run's first ticketed entry, with t0 as its ticket (ruling
// 5716255116 item 1): the run line names the last grant live at t0, and its use is held to the ticket maxima and
// charged to that grant and to P12a. It records no reservation, because it can never be recorded failed: a
// fixture step that fails ends the run with no trace. A plan line names its grant (index in the run's grant
// order, 0 the plain grant), records no writes, and its bytes and requests count in that grant's maxima and in
// P12a (5714969372 item 1). Each ticketed entry has one plan call of its own (5714969372 item 4) inside its
// window (5716255116 item 2): from the previous entry's ack (a failed entry's last clock; t0 for the fixture
// step and the first lane entry) up to its ticket, both inclusive. Plans pair with entries in clock order, so a
// plan before its entry's window, or a second plan for one entry, serves no entry, and entries sharing one plan
// leave one without. A failed command keeps its sequence number n (5714969372 item 3). Sums saturate, so the
// P12a envelope (the header's prior cumulative usage, plan calls, fixture steps, commands, renewals) and the
// per-grant maxima cannot wrap.
// Trace v2 (D4: grouped publication) keeps every rule above, with these changes; only a v2 trace can count toward
// V12a, and a v1 trace says so. The lane entry is a group line: its sequences first..last, its member commands, and
// one lane, ticket, plan call and receipt for all of them. A command line carries its own upload, made before its
// group's ticket and charged, with its own reservation, to the grant live at uploadStart (it needs no plan call: the
// payload size bounds it); the group's first sequence, its own sequence, and its own release clock ack, from which
// its delay runs. Here n only names a command: sequences and the state chain follow commit order, groups in ticket
// order, members in arrival order inside a group, a renewal taking the next one. A small upload may be ready first,
// so a later command may publish before an earlier one. A group that fails before commitEnd committed nothing: its
// members' seq is 0, first is the next free sequence and last the one before it. One that fails after it keeps its
// sequences and blocks the lane: no entry after it publishes. A member's ack is never before its group's CAS result,
// published or not. upload is none, verified or failed (a failed one keeps its whole charge). The fixture step's
// receipt says FULL and every later one INCREMENTAL; the frontier CAS reads back the image digest. At most
// maxWritesInFlight writes overlap, an upload, a sync and a CAS counting as one each while they run. An audit line is
// a full restore outside the lane of the published sequence seq, t to end, charged without a plan call to the grant
// live at t; it passes only at that position's T and image digest, and covers every publication up to it. An audit is
// due dueMs after the last covered position (the fixture step at t0 at first) or at the duePublications-th
// publication after it, whichever is first. AUDIT-FAILED: any audit that did not pass, retried or not. AUDIT-OVERDUE:
// a publication stayed uncovered for over overdueMs, up to the audit that covered it or, after one that failed, up to
// the run's last lane clock. AUDIT-MISSING: an audit fell due before that clock and none is recorded after the last
// that covered anything; or, in mid-run, a second due point (2 x dueMs, or the 2 x duePublications-th publication)
// passed with no audit started or still running; an audit that covers nothing new does not count. The first two are a
// miss of V12a; the third is neither a pass nor shown to be a miss. The fixed schedule is never idle, so D4's idle
// audits are not judged, nor is a start later than its first due point.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type limits struct {
	Ms, Bytes, Writes, Requests int64 `json:",omitempty"`
}

type slot struct {
	Kind         string
	PayloadBytes int64
}

type procedure struct {
	Schema, Sources, Litestream                                         string
	Seed, Runs, DbMinBytes, DbMaxInitialBytes, DbMaxBytes, StepTimeoutS int64
	WarmupMs, DurationMs, CadenceMs, CasMinSpacingMs                    int64
	MaxWritesInFlight                                                   int64
	Group                                                               struct{ Max int64 }
	Audit                                                               struct{ DueMs, DuePublications, OverdueMs int64 }
	Burst                                                               struct{ AtMs, Count int64 }
	Mix                                                                 []slot
	Grant, Control, Ticket, Envelope                                    limits
	Thresholds                                                          struct{ P95Ms, MaxMs, BurstMs int64 }
}

// fixed is the only procedure accepted, value for value from docs/reference/deployment-parameters.md:
// litestream, casMinSpacingMs, group and audit P4 L64; maxWritesInFlight P12b L76; envelope P12a L75; grant, control and ticket P12b L76; runs, cadence,
// duration, burst count and thresholds P13 L77; seed and database bytes L92; mix sizes and burst minute
// L96; warm-up L98. This trace contract's own: the schema, sources, the 120 s step timeout, and the mix
// kind labels, its names for L96's four command categories in order (package/annotation revision update,
// attempt/result transition, Finding/review result update, target or command-reconciliation update).
var fixed = procedure{Schema: "prifly/qualification/early-publication/v2", Litestream: "0.5.20", Seed: 9216, Runs: 3,
	Sources:           "docs/reference/deployment-parameters.md P4, P12a, P12b, P13 fixed fixture and measurement method; D3 contract C3 as D4 changes it",
	MaxWritesInFlight: 2, Group: struct{ Max int64 }{16}, Audit: struct{ DueMs, DuePublications, OverdueMs int64 }{5 * 60000, 20, 15 * 60000},
	DbMinBytes: 48 << 20, DbMaxInitialBytes: 52 << 20, DbMaxBytes: 64 << 20, StepTimeoutS: 120,
	WarmupMs: 5 * 60000, DurationMs: 30 * 60000, CadenceMs: 15000, CasMinSpacingMs: 1100,
	Burst: struct{ AtMs, Count int64 }{15 * 60000, 10}, Thresholds: struct{ P95Ms, MaxMs, BurstMs int64 }{10000, 30000, 120000},
	Mix:   []slot{{"package-revision", 256 << 10}, {"attempt-result", 1 << 20}, {"finding-review", 64 << 10}, {"target-reconciliation", 16 << 10}},
	Grant: limits{10 * 60000, 1 << 30, 4096, 10000}, Control: limits{0, 768 << 20, 3072, 24576},
	Ticket: limits{0, 256 << 20, 1024, 8192}, Envelope: limits{0, 8 << 30, 0, 100000}}

// Size guards of this layer, not authority values: the fixed workload is 150 commands a run (warm-up
// and duration at the 15 s cadence plus the burst of 10, L77/L98) over three runs, about 450 command
// lines of under 1 KiB each, so 4,096 lines of at most 4,096 bytes bound memory with ample headroom:
// the whole trace is read under its byte bound, and each line's length is checked before it is decoded.
const maxLines, maxLine, maxProcedure = 4096, 4096, 1 << 16

type clocks struct {
	Ticket, CommitStart, CommitEnd, SyncStart, SyncEnd, RestoreStart, RestoreEnd, CasStart, CasEnd, Ack int64
}

type event struct {
	clocks
	Ev, Schema, Prefix, Lineage, Generator, Litestream, Kind, Outcome, Reason                  string
	ProcedureSha256, RunnerSha256, EvaluatorSha256, ProbeSha256, ManifestSha256                string
	Before, After, PayloadSha256, RestoredPayloadSha256, Txid, RestoreTxid, CasTxid, Integrity string
	Run, N, Seed, DbBytes, T0, T, Deadline, Arrival, Submit, PriorBytes, PriorRequests         int64
	PayloadBytes, RestoredSeq, CasSeq, Bytes, Writes, Requests, Grant                          int64
	ReservedBytes, ReservedWrites, ReservedRequests                                            int64
	Verification, Image, CasImage, Upload                                                      string
	First, Last, Group, Seq, UploadStart, UploadEnd, End                                       int64
	Members                                                                                    []int64
	renewal                                                                                    bool
}

const lane = " ticket commitStart commitEnd syncStart syncEnd restoreStart restoreEnd casStart casEnd ack"

// reserved is the ticket a ticketed lane entry reserved, and was charged, before its first step.
const reserved = " reservedBytes reservedWrites reservedRequests"

const renewal = "ev run t deadline outcome reason bytes writes requests txid lineage restoreTxid restoredSeq integrity casSeq casTxid" + lane + reserved

// results are the strings a failed command, which never reached its result, may leave empty.
const results = " after txid lineage restoreTxid restoredPayloadSha256 integrity casTxid image casImage "

const traceV1, traceV2 = "prifly/qualification/early-publication-trace/v1", "prifly/qualification/early-publication-trace/v2"

var keys = map[string]string{
	"trace": "ev schema procedureSha256 runnerSha256 evaluatorSha256 probeSha256 manifestSha256 priorBytes priorRequests",
	"run":   "ev run t0 grant prefix lineage generator seed litestream dbBytes bytes writes requests",
	"grant": "ev run t deadline",
	"plan":  "ev run t grant bytes writes requests",
	"cmd": "ev run n kind arrival submit outcome reason bytes writes requests payloadSha256 payloadBytes before after " +
		"dbBytes txid lineage restoreTxid restoredSeq restoredPayloadSha256 integrity casSeq casTxid" + lane + reserved,
}

const receipt = " verification image casImage"

var keysV2 = map[string]string{
	"trace": keys["trace"], "grant": keys["grant"], "plan": keys["plan"], "run": keys["run"] + " txid verification image",
	"group": "ev run first last members outcome reason bytes writes requests txid lineage restoreTxid restoredSeq integrity casSeq casTxid" + receipt + lane + reserved,
	"cmd": "ev run n kind arrival submit outcome reason bytes writes requests payloadSha256 payloadBytes before after dbBytes " +
		"restoredPayloadSha256 upload uploadStart uploadEnd group seq ack" + reserved,
	"audit": "ev run t end seq txid image outcome reason bytes writes requests" + reserved,
}

type laneEntry struct {
	event
	grant int
	from  int64 // plan window start: the lane clock before this entry (the fixture step, t0 alone, precedes the first)
}

var findings = map[string]bool{} // the codes reported

func check(bad bool, code string, run, n int64, reason string) bool {
	if bad {
		fmt.Printf("REJECT %s run %d n %d: %s\n", code, run, n, reason)
		findings[code] = true
	}
	return bad
}

// escape reads string escapes left to right; a 6-byte match is a surrogate escape outside a pair.
var escape = regexp.MustCompile(`\\(u[dD][89abAB]..\\u[dD][c-fC-F]..|u[dD][89a-fA-F]..|.)`)

func fail(format string, a ...any) { fmt.Fprintf(os.Stderr, "fixture: "+format+"\n", a...); os.Exit(2) }

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// add sums non-negative use, saturating at MaxInt64 instead of wrapping.
func add(a, b int64) int64 { return min(a, math.MaxInt64-b) + b }

// scan fails on an object that holds a key twice, at any depth, and on a number token that is not an
// unsigned integer literal in 0..2^53-1.
func scan(d *json.Decoder) error {
	t, err := d.Token()
	if n, num := t.(json.Number); num {
		_, err = strconv.ParseUint(string(n), 10, 53)
	}
	if open, _ := t.(json.Delim); err != nil || open != '{' && open != '[' {
		return err
	}
	seen := map[any]bool{}
	for d.More() {
		if t == json.Delim('{') {
			k, _ := d.Token()
			if seen[k] {
				return fmt.Errorf("duplicate key %v", k)
			}
			seen[k] = true
		}
		if err := scan(d); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

// canon renames Go field names to JSON keys (first letter lowered).
func canon(v any) any {
	switch t := v.(type) {
	case []any:
		for i := range t {
			t[i] = canon(t[i])
		}
	case map[string]any:
		m := map[string]any{}
		for k, x := range t {
			m[strings.ToLower(k[:1])+k[1:]] = canon(x)
		}
		return m
	}
	return v
}

// strict decodes doc into v and returns doc as read (loose) and v as re-encoded (round): the two are
// equal only when every key is an exact field name and no field is missing, null or of the wrong type
// (a wrong-typed value leaves its field's zero value, which round then shows). v is filled even when ok
// is false, so ok alone refuses what the byte and token checks refuse.
func strict(doc []byte, v any) (loose, round any, ok bool) {
	_ = json.Unmarshal(doc, v)
	d := json.NewDecoder(bytes.NewReader(doc))
	d.UseNumber()
	if !utf8.Valid(doc) || slices.ContainsFunc(escape.FindAll(doc, -1), func(m []byte) bool { return len(m) == 6 }) ||
		json.Unmarshal(doc, &loose) != nil || scan(d) != nil {
		return nil, nil, false
	}
	out, _ := json.Marshal(v)
	_ = json.Unmarshal(out, &round)
	return loose, canon(round), true
}

// parse reads one trace line under the grammar above, by the key table of the trace's version.
func parse(line []byte, v2 bool) (e event, ok bool) {
	keys, renewal, done := keys, renewal, "published"
	if v2 {
		keys, renewal = keysV2, renewal+receipt
	}
	l, r, ok := strict(line, &e)
	loose, _ := l.(map[string]any)
	round, _ := r.(map[string]any)
	if e.Ev == "audit" {
		done = "passed"
	}
	want := strings.Fields(keys[e.Ev])
	if _, ticket := loose["ticket"]; e.Ev == "grant" && ticket {
		want, e.renewal = strings.Fields(renewal), true
	}
	for k := range round {
		if !slices.Contains(want, k) {
			delete(round, k)
		}
	}
	_, outcome := loose["outcome"]
	failed := e.Outcome == "failed"
	ok = ok && keys[e.Ev] != "" && reflect.DeepEqual(loose, round) && (!outcome || failed || e.Outcome == done)
	for k, x := range loose {
		s, str := x.(string)
		ok = ok && x != nil && (!str || k == "reason" && (s == "") != failed || k != "reason" && (s != "" || failed && strings.Contains(results, " "+k+" ")))
	}
	return e, ok
}

func main() {
	if len(os.Args) != 3 {
		fail("usage: fixture PROCEDURE TRACE")
	}
	var in [2][]byte
	for i, limit := range []int{maxProcedure, maxLines * (maxLine + 1)} {
		f, err := os.Open(os.Args[i+1])
		b, err2 := io.ReadAll(io.LimitReader(f, int64(limit)+1))
		if in[i] = b; err != nil || err2 != nil || len(b) > limit {
			fail("cannot read procedure or trace within %d bytes", limit)
		}
	}
	var p procedure
	if loose, round, ok := strict(in[0], &p); !ok || !reflect.DeepEqual(loose, round) || !reflect.DeepEqual(p, fixed) {
		fail("procedure is not the fixed P4/P12a/P12b/P13 procedure")
	}
	var arrivals []int64
	for a := int64(0); a < p.WarmupMs+p.DurationMs; a += p.CadenceMs {
		arrivals = append(arrivals, a)
		for k := int64(0); a == p.WarmupMs+p.Burst.AtMs && k < p.Burst.Count; k++ {
			arrivals = append(arrivals, a)
		}
	}
	var head, plans event
	runs, grants, planned, cmds := map[int64]event{}, map[int64][]event{}, map[int64][]event{}, map[[2]int64]event{}
	groups, audits := map[int64][]event{}, map[int64][]event{}
	lines := bytes.Split(bytes.TrimSuffix(in[1], []byte("\n")), []byte("\n"))
	if len(lines) > maxLines {
		fail("trace over %d lines", maxLines)
	}
	for i, line := range lines {
		if len(line) > maxLine {
			fail("malformed trace line %d", i+1) // before any decoding, so parse never sees more than maxLine bytes
		}
		e, ok := parse(line, head.Schema == traceV2)
		if !ok || (i == 0) != (e.Ev == "trace") {
			fail("malformed trace line %d", i+1)
		}
		check(e.Ev != "trace" && (e.Run < 1 || e.Run > p.Runs), "SEQUENCE", e.Run, e.N, fmt.Sprintf("event outside runs 1..%d", p.Runs))
		switch e.Ev {
		case "trace":
			head = e
		case "run":
			_, dup := runs[e.Run]
			check(dup, "IDENTITY", e.Run, 0, "run recorded twice")
			runs[e.Run] = e
		case "grant":
			grants[e.Run] = append(grants[e.Run], e)
		case "plan":
			plans.Bytes, plans.Requests = add(plans.Bytes, e.Bytes), add(plans.Requests, e.Requests)
			planned[e.Run] = append(planned[e.Run], e)
		case "group":
			groups[e.Run] = append(groups[e.Run], e)
		case "audit":
			audits[e.Run] = append(audits[e.Run], e)
		case "cmd":
			_, dup := cmds[[2]int64{e.Run, e.N}]
			check(dup, "SEQUENCE", e.Run, e.N, "command recorded twice")
			check(e.N < 1 || e.N > int64(len(arrivals)), "SEQUENCE", e.Run, e.N, "command outside the fixed schedule")
			cmds[[2]int64{e.Run, e.N}] = e
		}
	}
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	subject := []string{head.ProcedureSha256, head.RunnerSha256, head.EvaluatorSha256, head.ProbeSha256, head.ManifestSha256}
	for _, h := range subject {
		check(!hex.MatchString(h), "IDENTITY", 0, 0, "subject identity is not a SHA-256")
	}
	src, err := os.ReadFile(filepath.Join(filepath.Dir(os.Args[1]), "fixture.go")) // unreadable: the trace cannot be bound
	check(err != nil || head.Schema != traceV1 && head.Schema != traceV2 || head.ProcedureSha256 != sum(in[0]) || head.EvaluatorSha256 != sum(src),
		"IDENTITY", 0, 0, "trace is not bound to this procedure file and evaluator source")
	fmt.Printf("SUBJECT procedure %s runner %s evaluator %s probe %s manifest %s\n", subject[0], subject[1], subject[2], subject[3], subject[4])
	v2 := head.Schema == traceV2
	if !v2 {
		fmt.Println("TRACE v1: one command per publication, judged by the v1 rules; it cannot count toward D4 V12a")
	}
	seen, first, miss := map[string]bool{}, runs[1], false
	usedBytes, usedRequests := add(head.PriorBytes, plans.Bytes), add(head.PriorRequests, plans.Requests)
	for r := int64(1); r <= p.Runs; r++ {
		ru, ok := runs[r]
		check(!ok || seen[ru.Prefix] || seen[ru.Lineage] || ru.Generator != first.Generator ||
			ru.Seed != p.Seed || ru.Litestream != p.Litestream || ru.DbBytes < p.DbMinBytes || ru.DbBytes > p.DbMaxInitialBytes,
			"IDENTITY", r, 0, "run missing, reused prefix/lineage, or fixture identity/size differs from the procedure")
		check(ok && (ru.Bytes < 1 || ru.Writes < 1 || ru.Requests < 1), "LEDGER", r, 0, "fixture step records no remote use")
		seen[ru.Prefix], seen[ru.Lineage] = true, true
		usedBytes, usedRequests = add(usedBytes, ru.Bytes), add(usedRequests, ru.Requests)
		check(ok && v2 && (ru.Verification != "FULL" || !hex.MatchString(ru.Image)), "RECEIPT", r, 0, "fixture step's receipt is not a FULL check with an image SHA-256")
		grantAt := func(t int64) int { // the last grant live at clock t, or -1
			gi := -1
			for k, g := range grants[r] {
				if g.T <= t && t <= g.Deadline {
					gi = k
				}
			}
			return gi
		}
		use := make([]limits, len(grants[r]))
		charge := func(gi int, e event) {
			u := &use[gi]
			u.Bytes, u.Writes, u.Requests = add(u.Bytes, e.Bytes), add(u.Writes, e.Writes), add(u.Requests, e.Requests)
		}
		ledger := func(e event, n, w int64, ticketed, done bool) { // w: the least bytes and writes of a send, 0 for an audit's reads
			check(e.Bytes > p.Ticket.Bytes || e.Writes > p.Ticket.Writes || e.Requests > p.Ticket.Requests,
				"LEDGER", r, n, "remote use exceeds the pre-send ticket")
			check(e.ReservedBytes > p.Ticket.Bytes || e.ReservedWrites > p.Ticket.Writes || e.ReservedRequests > p.Ticket.Requests,
				"LEDGER", r, n, "reservation exceeds the pre-send ticket")
			check(done && (e.Bytes < w || e.Writes < w || e.Requests < 1), "LEDGER", r, n, "publication records no remote use")
			check(ticketed && (e.ReservedBytes < w || e.ReservedWrites < w || e.ReservedRequests < 1),
				"LEDGER", r, n, "ticketed entry records no reservation")
			check(!done && ticketed && (e.Bytes != e.ReservedBytes || e.Writes != e.ReservedWrites || e.Requests != e.ReservedRequests),
				"LEDGER", r, n, "failed ticketed entry does not record its reservation, which is charged in full")
		}
		writes := [][3]int64{} // start, end, n of each upload, sync and CAS
		lane, renewalFailed := []laneEntry{}, false
		for k, g := range grants[r] {
			check(g.Deadline < g.T || g.Deadline-g.T > p.Grant.Ms, "EXPIRED-PERMIT", r, 0, fmt.Sprintf("grant %d ends before it starts or lasts over %dms", k, p.Grant.Ms))
			check(g.renewal != (k > 0), "RENEWAL", r, 0, fmt.Sprintf("grant %d: only a grant after the first is a renewal", k))
			if k > 0 {
				check(g.Ticket < grants[r][k-1].T || g.Ticket > grants[r][k-1].Deadline || g.Outcome == "published" && g.T < g.Ack,
					"RENEWAL", r, 0, fmt.Sprintf("grant %d is not a ticketed publication reserved inside the grant it renews", k))
				if g.Outcome != "published" { // an honest failed renewal, retained: it opens nothing and its run misses
					check(g.T != 0 || g.Deadline != 0, "RENEWAL", r, 0, fmt.Sprintf("grant %d: a failed renewal opens no grant", k))
					fmt.Printf("FAILURE run %d grant %d kind renewal reason %s\n", r, k, g.Reason)
					renewalFailed = true
				}
				check(g.Outcome == "published" && (g.RestoreTxid != g.Txid || g.CasTxid != g.Txid || g.Lineage != ru.Lineage),
					"WRONG-T", r, 0, fmt.Sprintf("grant %d: renewal restore or frontier T/lineage is not the synced T", k))
				check(g.Outcome == "published" && g.Integrity != "ok", "WRONG-RESULT", r, 0, fmt.Sprintf("grant %d: renewal restore integrity is not ok", k))
				lane = append(lane, laneEntry{event: g, grant: k - 1})
			}
		}
		owner := map[int64]event{} // the group of each v2 command
		for _, g := range groups[r] {
			if len(g.Members) > 0 {
				g.N = g.Members[0]
			}
			check(len(g.Members) < 1 || int64(len(g.Members)) > p.Group.Max, "GROUP-SIZE", r, g.N, fmt.Sprintf("group of %d members, not 1 to %d", len(g.Members), p.Group.Max))
			usedBytes, usedRequests = add(usedBytes, g.Bytes), add(usedRequests, g.Requests)
			if gi := grantAt(g.Ticket); !check(gi < 0, "EXPIRED-PERMIT", r, g.N, fmt.Sprintf("remote use or publication without a ticket inside a live grant of at most %dms", p.Grant.Ms)) {
				lane = append(lane, laneEntry{event: g, grant: gi})
			}
			if g.Outcome == "failed" {
				fmt.Printf("FAILURE run %d group %d kind group reason %s\n", r, g.First, g.Reason)
			}
			for _, n := range g.Members {
				_, dup := owner[n]
				check(dup, "DUPLICATE-RELEASE", r, n, "command is a member twice")
				owner[n] = g
				c := cmds[[2]int64{r, n}]
				check(c.Group != g.First, "MEMBER", r, n, "group lists a command that is missing or names another group")
				check(c.Upload != "verified" || c.UploadEnd > g.Ticket, "UPLOAD", r, n, "artifact not read-verified before its group's ticket")
				check(c.Outcome != g.Outcome || c.Ack > g.Ack, "PARTIAL-RELEASE", r, n, "member not released, or not failed, together with its group")
				check((c.Outcome == "published" || c.Ack != 0) && (c.Ack < g.CasEnd || c.Ack != 0 && g.CasEnd == 0), "EARLY-ACK", r, n, "acknowledged before the frontier CAS result")
			}
		}
		const noOp = "no state change, replayed or resized payload, or broken state chain"
		lat, burst, failures, failed := []int64{}, int64(0), int64(0), 0
		payloads, prev := map[string]bool{}, event{}
		for i, a := range arrivals {
			n, m := int64(i+1), p.Mix[i%len(p.Mix)]
			c, ok := cmds[[2]int64{r, n}]
			if check(!ok, "DROPPED", r, n, "command missing; every latency, failure and timeout is retained") {
				continue
			}
			send := c.Ticket // the clock its own remote use starts at
			if v2 {
				send = c.UploadStart
				g, in := owner[n]
				check(!in && (c.Outcome == "published" || c.Group != 0 || c.Seq != 0 || c.Ack != 0), "MEMBER", r, n, "command released or numbered outside a group that lists it")
				c.Txid, c.Lineage, c.RestoreTxid, c.CasTxid, c.Integrity = g.Txid, g.Lineage, g.RestoreTxid, g.CasTxid, g.Integrity
				check(!slices.Contains([]string{"none", "verified", "failed"}, c.Upload) || (c.Upload == "none") != (send == 0) || c.UploadEnd < send,
					"UPLOAD", r, n, "upload state and clocks disagree")
				ledger(c, n, 1, send != 0, c.Upload != "failed" && send != 0)
				writes = append(writes, [3]int64{send, c.UploadEnd, n})
			}
			check(c.Kind != m.Kind || c.Arrival != a || c.Submit != ru.T0+a || (send != 0 && send < c.Submit),
				"SCHEDULE", r, n, "kind, arrival or submission clock is not the fixed schedule")
			usedBytes, usedRequests = add(usedBytes, c.Bytes), add(usedRequests, c.Requests)
			gi := grantAt(send)
			live := gi >= 0 && send != 0
			if live && v2 {
				charge(gi, c)
			} else if live {
				c.Members = []int64{n}
				lane = append(lane, laneEntry{event: c, grant: gi})
			}
			check(!live && (c.clocks != clocks{} || send != 0 || c.UploadEnd != 0 || c.Outcome == "published" || c.Bytes != 0 || c.Writes != 0 || c.Requests != 0 ||
				c.ReservedBytes != 0 || c.ReservedWrites != 0 || c.ReservedRequests != 0),
				"EXPIRED-PERMIT", r, n, fmt.Sprintf("remote use or publication without a ticket inside a live grant of at most %dms", p.Grant.Ms))
			l := int64(math.MaxInt64)
			if c.Outcome == "published" {
				check(c.After == c.Before || !hex.MatchString(c.PayloadSha256) || c.PayloadBytes != m.PayloadBytes || payloads[c.PayloadSha256] ||
					(!v2 && prev.After != "" && prev.After != c.Before), "NO-OP", r, n, noOp)
				check(c.DbBytes < 1 || c.DbBytes > p.DbMaxBytes, "IDENTITY", r, n, fmt.Sprintf("database size missing or over %d bytes", p.DbMaxBytes))
				payloads[c.PayloadSha256], prev = true, c
				check(c.RestoreTxid != c.Txid || c.CasTxid != c.Txid || c.Lineage != ru.Lineage,
					"WRONG-T", r, n, "restore or frontier T/lineage is not the synced T")
				check(c.Integrity != "ok" || c.RestoredPayloadSha256 != c.PayloadSha256,
					"WRONG-RESULT", r, n, "restored database does not hold the exact command result")
				l = c.Ack - c.Submit
				fmt.Printf("LATENCY run %d n %d kind %s arrival %d ms %d\n", r, n, c.Kind, a, l)
			} else {
				failed++
				fmt.Printf("FAILURE run %d n %d kind %s arrival %d reason %s\n", r, n, c.Kind, a, c.Reason)
			}
			if a >= p.WarmupMs {
				lat, failures = append(lat, l), failures+l/math.MaxInt64
			}
			if i > 0 && a == p.WarmupMs+p.Burst.AtMs && arrivals[i-1] == a {
				burst = max(burst, l)
			}
		}
		sort.SliceStable(lane, func(i, j int) bool { return lane[i].Ticket < lane[j].Ticket })
		free, lastCas, lastN, renewals := int64(0), int64(math.MinInt64/2), int64(0), int64(0)
		pubs := []event{{T: ru.T0, Txid: ru.Txid, Image: ru.Image}}   // the published positions: Seq, T its CAS result, Txid, Image
		blocked, unresolved, seq, state := false, false, int64(0), "" // v2: a committed group failed; the last sequence and state in commit order
		for i, e := range lane {
			lane[i].from = free
			published, reached, last := e.Outcome == "published", true, e.Ticket
			check(blocked && published, "RENEWAL", r, e.N, "entry published after a failed renewal blocked the lane")
			check(unresolved && published, "LANE", r, e.N, "entry published after a failed committed group blocked the lane")
			blocked = blocked || e.renewal && !published
			unresolved = unresolved || v2 && !e.renewal && !published && e.CommitEnd != 0
			before := seq
			if v2 {
				lastN = 0 // arrival order holds inside a group, not between groups
			}
			for _, n := range e.Members {
				check(n <= lastN, "OLD-FRONTIER", r, n, fmt.Sprintf("command entered the lane after command %d; the frontier moved backwards", lastN))
				lastN = n
				c := cmds[[2]int64{r, n}]
				if e.CommitEnd != 0 {
					seq++
				}
				check(v2 && (e.CommitEnd != 0 && c.Seq != seq || e.CommitEnd == 0 && c.Seq != 0), "SEQUENCE", r, n, "member's sequence is not the next in commit order, or not 0 though it never committed")
				if v2 && published {
					check(state != "" && state != c.Before, "NO-OP", r, n, noOp)
					state = c.After
				}
			}
			if e.renewal {
				renewals, seq = renewals+1, seq+1
			}
			want := lastN + renewals
			check(v2 && !e.renewal && (e.First != before+1 || e.Last != seq), "SEQUENCE", r, e.N, "group's first and last sequence are not those its members took")
			if v2 {
				want = seq
				writes = append(writes, [3]int64{e.SyncStart, e.SyncEnd, e.N}, [3]int64{e.CasStart, e.CasEnd, e.N})
			}
			if v2 && published {
				check(e.Verification != "INCREMENTAL", "RECEIPT", r, e.N, "publication after the fixture step not verified incrementally")
				check(!hex.MatchString(e.Image) || e.CasImage != e.Image || e.Image == pubs[len(pubs)-1].Image,
					"WRONG-DIGEST", r, e.N, "image digest is not a new SHA-256 that the frontier CAS reads back")
				pubs = append(pubs, event{Seq: e.CasSeq, T: e.CasEnd, Txid: e.Txid, Image: e.Image})
			}
			for _, seq := range []int64{e.RestoredSeq, e.CasSeq} {
				check(published && seq < want, "OLD-FRONTIER", r, e.N, fmt.Sprintf("restore or frontier at sequence %d", seq))
				check(published && seq > want, "LATER-FRONTIER", r, e.N, fmt.Sprintf("restore or frontier at sequence %d", seq))
			}
			for _, t := range []int64{e.Ticket, e.CommitStart, e.CommitEnd, e.SyncStart, e.SyncEnd, e.RestoreStart, e.RestoreEnd, e.CasStart, e.CasEnd} {
				reached = reached && (t != 0 || published)
				check(reached && t < free || !reached && t != 0, "LANE", r, e.N, "step clock out of lane order; commands run one at a time")
				check(published && t-last > p.StepTimeoutS*1000, "STEP-TIMEOUT", r, e.N, fmt.Sprintf("a published step lasted over %ds", p.StepTimeoutS))
				free, last = max(free, t), t
			}
			check(published && e.Ack < e.CasEnd, "EARLY-ACK", r, e.N, "acknowledged before the frontier CAS result")
			free = max(free, e.Ack)
			if e.CasStart != 0 {
				check(e.CasStart-lastCas < p.CasMinSpacingMs, "PACING", r, e.N, fmt.Sprintf("CAS write under %dms after the previous one", p.CasMinSpacingMs))
				lastCas = e.CasStart
			}
			ledger(e.event, e.N, 1, e.Ticket != 0, published)
			charge(e.grant, e.event)
		}
		sort.SliceStable(audits[r], func(i, j int) bool { return audits[r][i].T < audits[r][j].T })
		covered, tried, busy := 0, false, int64(0) // the last covered position, whether an audit after it failed, the last audit's end
		dueAt := func(k int64) int64 {             // when the k-th audit after the last covered position falls due
			at := pubs[covered].T + k*p.Audit.DueMs
			if i := covered + int(k*p.Audit.DuePublications); i < len(pubs) {
				at = min(at, pubs[i].T)
			}
			return at
		}
		for _, e := range audits[r] {
			second := dueAt(2)
			check(!tried && second < min(e.T, free) && second >= busy, "AUDIT-MISSING", r, 0, fmt.Sprintf("no audit started after sequence %d before a second was due at %d", pubs[covered].Seq, second))
			usedBytes, usedRequests = add(usedBytes, e.Bytes), add(usedRequests, e.Requests)
			check(e.End < e.T || e.T < busy, "AUDIT-OVERLAP", r, 0, fmt.Sprintf("audit at %d ends before it starts, or starts before the one before it ended", e.T))
			busy = max(busy, e.End)
			if gi := grantAt(e.T); !check(gi < 0, "EXPIRED-PERMIT", r, 0, fmt.Sprintf("audit at %d outside a live grant", e.T)) {
				charge(gi, e)
			}
			ledger(e, 0, 0, true, e.Outcome == "passed")
			check(e.Writes > 0 || e.ReservedWrites > 0, "LEDGER", r, 0, "audit records writes")
			at := slices.IndexFunc(pubs, func(q event) bool { return q.Seq == e.Seq && q.T <= e.T })
			check(at < 0, "AUDIT-POSITION", r, 0, fmt.Sprintf("audit at %d names no position published before it", e.T))
			bad := check(e.Outcome != "passed" || at >= 0 && (e.Txid != pubs[at].Txid || e.Image != pubs[at].Image),
				"AUDIT-FAILED", r, 0, fmt.Sprintf("audit at %d of sequence %d failed, or its T or image digest is not the recorded one", e.T, e.Seq))
			tried = tried || bad
			if !bad && at > covered {
				check(e.End-pubs[covered+1].T > p.Audit.OverdueMs, "AUDIT-OVERDUE", r, 0, fmt.Sprintf("sequence %d uncovered for over %dms", pubs[covered+1].Seq, p.Audit.OverdueMs))
				covered, tried = at, false
			}
		}
		if rest := pubs[covered+1:]; len(rest) > 0 {
			check(tried && free-rest[0].T > p.Audit.OverdueMs, "AUDIT-OVERDUE", r, 0, fmt.Sprintf("sequence %d uncovered for over %dms", rest[0].Seq, p.Audit.OverdueMs))
			check(v2 && !tried && dueAt(1) < free, "AUDIT-MISSING", r, 0, fmt.Sprintf("no audit recorded after sequence %d, though one was due at %d", pubs[covered].Seq, dueAt(1)))
		}
		for _, w := range writes {
			inFlight := int64(0)
			for _, o := range writes {
				if o[0] > 0 && o[0] <= w[0] && (w[0] < o[1] || o[1] == 0) { // no end recorded: still in flight
					inFlight++
				}
			}
			check(inFlight > p.MaxWritesInFlight, "WRITES", r, w[2], fmt.Sprintf("%d writes in flight, over %d", inFlight, p.MaxWritesInFlight))
		}
		ts, got := []int64{}, 0
		for _, e := range planned[r] {
			gi := grantAt(e.T)
			check(e.Writes > 0, "LEDGER", r, 0, "plan call records writes")
			if !check(int64(gi) != e.Grant, "EXPIRED-PERMIT", r, 0, "plan call outside the live grant it names") {
				u := &use[gi]
				u.Bytes, u.Requests = add(u.Bytes, e.Bytes), add(u.Requests, e.Requests)
			}
			ts = append(ts, e.T)
		}
		gi := grantAt(ru.T0)
		check(ok && (ru.Bytes > p.Ticket.Bytes || ru.Writes > p.Ticket.Writes || ru.Requests > p.Ticket.Requests), "LEDGER", r, 0, "fixture step exceeds the pre-send ticket")
		if !check(ok && int64(gi) != ru.Grant, "EXPIRED-PERMIT", r, 0, "fixture step outside the grant it names, live at t0") && ok {
			charge(gi, ru)
		}
		slices.Sort(ts)
		for _, e := range append([]laneEntry{{event: event{clocks: clocks{Ticket: ru.T0}}, from: ru.T0}}, lane...) {
			for ; got < len(ts) && ts[got] < e.from; got++ {
				check(true, "PLAN", r, e.N, "plan call serves no entry: before this entry's window, or a second plan for the entry before")
			}
			if !check(got == len(ts) || ts[got] > e.Ticket, "PLAN", r, e.N, "no plan call of its own from the previous entry's ack (or t0) up to its ticket") {
				got++
			}
		}
		for ; got < len(ts); got++ {
			check(true, "PLAN", r, 0, "plan call serves no entry: after the run's last ticketed entry, or a second plan for it")
		}
		for k, u := range use {
			check(u.Bytes > p.Control.Bytes || u.Writes > p.Control.Writes || u.Requests > p.Control.Requests,
				"LEDGER", r, 0, fmt.Sprintf("grant %d ticket and plan use exceeds the P12b control/recovery grant maxima", k))
			if k > 0 {
				usedBytes, usedRequests = add(usedBytes, grants[r][k].Bytes), add(usedRequests, grants[r][k].Requests)
			}
		}
		if check(len(lat) == 0, "DROPPED", r, 0, "no measured command") {
			continue
		}
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		p95, worst := lat[int(math.Ceil(0.95*float64(len(lat))))-1], lat[len(lat)-1]
		meets := p95 <= p.Thresholds.P95Ms && worst <= p.Thresholds.MaxMs && burst <= p.Thresholds.BurstMs && !renewalFailed
		miss = miss || !meets
		if v2 { // the warm-up's failures included; printed whatever the verdict
			fmt.Printf("LIMITS run %d failed commands %d p95 %d of %d max %d of %d burst %d of %d audits %d\n",
				r, failed, p95, p.Thresholds.P95Ms, worst, p.Thresholds.MaxMs, burst, p.Thresholds.BurstMs, len(audits[r]))
		}
		fmt.Printf("RUN %d measured %d failures %d p95 %d max %d burst %d meets %t\n", r, len(lat), failures, p95, worst, burst, meets)
	}
	check(usedBytes > p.Envelope.Bytes || usedRequests > p.Envelope.Requests, "LEDGER", 0, 0, "trace exceeds the P12a envelope (prior use, plan calls, fixture steps, commands and renewals)")
	verdict := func(code int, v1, text string) {
		if text = "trace v2: " + text; !v2 {
			text = v1
		}
		fmt.Println("VERDICT: " + text)
		os.Exit(code)
	}
	parts, rejected := []string{}, "trace rejected; no feasibility result"
	if findings["AUDIT-FAILED"] || findings["AUDIT-OVERDUE"] {
		parts = append(parts, "a failed or overdue audit, so the run misses V12a")
	}
	if findings["AUDIT-MISSING"] {
		parts = append(parts, "a due audit has no record, which is not a pass and not shown to be a miss")
	}
	other := len(findings)
	for _, code := range []string{"AUDIT-FAILED", "AUDIT-OVERDUE", "AUDIT-MISSING"} {
		if findings[code] {
			other--
		}
	}
	switch {
	case other > 0 && len(parts) > 0:
		verdict(1, rejected, strings.Join(append(parts, "the trace is also rejected for other findings"), "; "))
	case other > 0:
		verdict(1, rejected, rejected)
	case len(parts) > 0:
		verdict(1, rejected, strings.Join(parts, "; "))
	case miss:
		text := "a run misses a fixed publication threshold; feasibility evidence only"
		verdict(3, text, text)
	}
	text := "every run meets the fixed publication thresholds; feasibility evidence only, not a "
	verdict(0, text+"Q13 PASS", text+"V12a PASS")
}
