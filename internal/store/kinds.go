package store

import (
	"cmp"
	"fmt"
	"strings"
)

// field is one column of a record's table, and where its value is in the record. An absent
// value is NULL, which the table refuses unless the column is optional.
type field struct{ name, path string }

// link is a table with one row for each reference in a list of the record.
type link struct {
	table, owner, list string
	columns            []field
}

// recordKind is where one kind of record goes, besides its bytes and history. Every value comes
// from the record's own bytes. An immutable kind's schema admits revision 1 only.
type recordKind struct {
	table   string // its table, where the kind's name is a word of SQL
	columns []field
	links   []link
	exempt  bool   // needs no event of its own
	own     bool   // made by the writer itself: no caller hands one in
	adds    string // the one member that a later revision may add. Every other keeps its value
	steps   map[string]step
}

// step is one value of the member "step", for a kind whose revisions are steps: which ones it may follow, and which
// members it may add, of which the first must be new. Every member that is there already keeps its value.
type step struct{ after, adds []string }

var inProject = field{"project_id", "project/id"}

// recordKinds has every kind of record. Each kind's table has its name, and an id and a revision.
var recordKinds = map[string]recordKind{
	"project":    {},
	"repository": {columns: []field{inProject}},
	"delivery_baseline": {columns: []field{inProject, {"predecessor_id", "predecessor/id"}},
		links: []link{{"delivery_baseline_member", "baseline_id", "members", []field{{"member_id", "id"}, {"member_revision", "revision"}}}}},
	"requirement": {columns: []field{inProject}},
	"work_item": {columns: []field{inProject, {"repository_id", "repository/id"}, {"delivery_baseline_id", "delivery_baseline/id"}, {"state", "state"}},
		links: []link{{"work_item_requirement", "work_item_id", "requirements", []field{{"requirement_id", "id"}, {"requirement_revision", "revision"}}}}},
	"work_item_dependency": {columns: []field{{"work_item_id", "work_item/id"}, {"prerequisite_id", "prerequisite/id"}, {"prerequisite_revision", "prerequisite/revision"}}},
	"work_item_blocker":    {columns: []field{{"work_item_id", "work_item/id"}, {"state", "state"}}},
	"worker_attempt": {columns: []field{{"job_id", "job/id"}, {"work_item_id", "work_item/id"}, {"subject_id", "subject/id"}, {"subject_revision", "subject/revision"},
		{"predecessor_id", "predecessor/id"},
		{"state", "state"}, {"terminal_result", "terminal_result"}}},
	"attempt_binding": {adds: "result", columns: []field{{"worker_attempt_id", "attempt/id"}, {"result_command_id", "result/command/id"},
		{"result_digest", "result/digest"}, {"result_size", "result/size"}}},
	"review_result": {columns: []field{{"work_item_id", "work_item/id"}, {"review_attempt_id", "attempt/id"}, {"round", "round"}, {"verdict", "verdict"}},
		links: []link{{"review_result_finding", "review_result_id", "findings", []field{{"finding_id", "id"}}}}},
	"finding": {columns: []field{inProject, {"subject_id", "subject/id"}, {"subject_revision", "subject/revision"},
		{"producing_attempt_id", "producer/worker_attempt/id"}, {"source_event_id", "producer/source_event/id"}, {"proposal", "proposal"},
		{"treatment", "treatment"}, {"work_item_id", "work_item/id"}, {"duplicate_of_id", "duplicate_of/id"}}},
	"validation_target":  {columns: []field{inProject, {"state", "state"}}},
	"package_annotation": {columns: []field{inProject}},
	"verification_evidence": {exempt: true, columns: []field{inProject, {"work_item_id", "subject/work_item/id"},
		{"worker_attempt_id", "producer/worker_attempt/id"}, {"artifact_digest", "artifact/digest"}, {"artifact_size", "artifact/size"}}},
	"attention_item": {columns: []field{{"source", "source"}, {"urgency", "urgency"}, {"condition", "condition"}, {"first_raised_at", "first_raised_at"},
		{"state", "state"}, {"owner_action_id", "owner_action/action/id"}, {"owner_action_digest", "owner_action/digest"}}},
	"attempt_report": {columns: []field{{"report_type", "report_type"}, {"worker_attempt_id", "worker_attempt/id"}, {"work_item_id", "work_item/id"},
		{"message_digest", "message/digest"}, {"message_size", "message/size"}}},
	"attempt_launch":      {steps: launchSteps, columns: []field{{"worker_attempt_id", "attempt/id"}, {"step", "step"}, {"user", "user"}, {"container", "container"}}},
	"provider_obligation": {steps: obligationSteps, columns: []field{{"conflict", "conflict"}, {"step", "step"}}},
	"storage_grant":       {adds: "retired", columns: []field{{"bytes", "bytes"}, {"retired_by", "retired/by"}, {"retired_bytes", "retired/bytes"}}},
	"validation_run": {steps: runSteps, columns: []field{inProject, {"step", "step"}},
		links: []link{{"validation_run_target", "validation_run_id", "targets", []field{{"target_id", "id"}, {"target_revision", "revision"}}}}},
	"worker_container": {steps: containerSteps, columns: []field{{"worker_attempt_id", "attempt/id"}, {"step", "step"}, {"container", "container"}}},
	"recovery_root":    {columns: []field{{"lineage", "lineage"}, {"position", "position"}, {"application_sequence", "application_sequence"}, {"image_digest", "image_digest"}}},
	// The parts of an imported plan are announced by the event of their package.
	"review_package": {columns: []field{inProject}}, "owner_action": {columns: []field{inProject}},
	"phase_release":   {columns: []field{inProject, {"initiative_id", "initiative"}, {"owner_action_id", "owner_action/id"}, {"replaces_id", "replaces/id"}}},
	"design_baseline": {exempt: true, columns: []field{inProject}},
	"planning_record": {exempt: true, columns: []field{inProject}}, "constraint": {exempt: true, table: "plan_constraint", columns: []field{inProject}},
	"implementation_envelope": {exempt: true, columns: []field{inProject}}, "execution_envelope": {exempt: true, columns: []field{inProject}},
	"verification_plan":      {exempt: true, columns: []field{inProject, {"work_item_id", "work_item/id"}}},
	"policy":                 {exempt: true, columns: []field{inProject}},
	"candidate":              {columns: []field{{"work_item_id", "work_item/id"}, {"worker_attempt_id", "attempt/id"}, {"verdict", "verdict"}, {"evidence_id", "evidence/id"}, {"updates_id", "updates/id"}}},
	"acceptance_certificate": {columns: []field{{"work_item_id", "work_item/id"}, {"candidate_id", "candidate/id"}, {"review_result_id", "review/id"}}},
	"incomplete_review":      {columns: []field{{"work_item_id", "work_item/id"}, {"worker_attempt_id", "attempt/id"}}},
	"conversation_entry":     {columns: []field{{"work_item_id", "work_item/id"}, {"source_id", "source/id"}, {"source_revision", "source/revision"}, {"predecessor_id", "predecessor/id"}}},
	"command_result":         {own: true, columns: []field{{"command_type", "command_type"}, {"command_type_version", "command_type_version"}, {"disposition", "disposition"}}},
	"ledger_event": {own: true, columns: []field{{"application_sequence", "provenance/application_sequence"}, {"event_index", "event_index"},
		{"event_type", "event_type"}, {"event_type_version", "event_type_version"}, {"subject_id", "subject/id"}, {"subject_revision", "subject/revision"},
		{"actor", "provenance/actor/id"}, {"causation_id", "provenance/causation/id"}}},
}

// containerSteps is how one container in the Workers' own engine is made and started (C4). It may be started again.
var containerSteps = map[string]step{
	"CREATE_ARMED":    {},
	"CREATE_OBSERVED": {[]string{"CREATE_ARMED"}, []string{"container"}},
	"START_ARMED":     {[]string{"CREATE_OBSERVED", "START_ARMED"}, nil},
	"RETIRED":         {[]string{"CREATE_ARMED", "CREATE_OBSERVED", "START_ARMED"}, nil},
}

// launchSteps is how one Worker Attempt is launched (C4). Its schema says what each step has to have.
var launchSteps = map[string]step{
	"CLAIMED":         {},
	"CREATE_ARMED":    {[]string{"CLAIMED"}, []string{"create", "keeps"}},
	"CREATE_OBSERVED": {[]string{"CREATE_ARMED"}, []string{"container"}},
	"START_ARMED":     {[]string{"CREATE_OBSERVED"}, nil},
	"LAUNCH_UNKNOWN":  {[]string{"START_ARMED"}, []string{"unknown"}},
	"SEEN_RUNNING":    {[]string{"START_ARMED", "LAUNCH_UNKNOWN"}, []string{"started", "pane"}},
	"PANE_KNOWN":      {[]string{"SEEN_RUNNING"}, []string{"pane"}},
	"PANE_LOST":       {[]string{"SEEN_RUNNING", "PANE_KNOWN"}, []string{"pane_lost"}},
	"ENDED":           {[]string{"START_ARMED", "LAUNCH_UNKNOWN", "SEEN_RUNNING", "PANE_KNOWN", "PANE_LOST"}, []string{"exit", "started"}},
	"RETIRED":         {[]string{"CLAIMED", "CREATE_OBSERVED", "START_ARMED", "LAUNCH_UNKNOWN", "SEEN_RUNNING", "PANE_KNOWN", "PANE_LOST", "ENDED"}, nil},
	"RELEASED":        {[]string{"RETIRED"}, nil},
}

// NeedsEvent is whether a changed record of this kind needs an event that names it.
func NeedsEvent(kind string) bool { return !recordKinds[kind].exempt }

// obligationSteps is what becomes of one mutation at a provider (C7). Only what was never armed is known to be unsent.
var obligationSteps = map[string]step{
	"PREPARED":   {},
	"SEND_ARMED": {[]string{"PREPARED"}, []string{"armed_by"}},
	"UNKNOWN":    {[]string{"SEND_ARMED"}, []string{"unknown"}},
	"SUCCEEDED":  {[]string{"SEND_ARMED", "UNKNOWN"}, []string{"evidence"}},
	"FAILED":     {[]string{"PREPARED", "SEND_ARMED", "UNKNOWN"}, []string{"evidence"}},
}

// runSteps is what becomes of one Validation Run.
var runSteps = map[string]step{
	"QUEUED":      {},
	"RUNNING":     {[]string{"QUEUED"}, []string{"attempt"}},
	"COMPLETED":   {[]string{"RUNNING"}, []string{"results"}},
	"INTERRUPTED": {[]string{"QUEUED", "RUNNING"}, []string{"reason"}},
}

// at is the value at a path of a decoded record, or nil.
func at(v any, path string) any {
	for _, name := range strings.Split(path, "/") {
		m, _ := v.(map[string]any)
		v = m[name]
	}
	return v
}

// blobs is the location of an artifact whose bytes are in artifact_blob, before its digest.
const blobs = "sqlite:artifact_blob/"

// inline is the digest in the location of evidence that says the database itself holds its body,
// and whether it says so. Only evidence is checked: an artifact that another kind names, such as
// a Worker Attempt's manifest, is not.
func (r row) inline() (string, bool) {
	location, _ := at(r.value, "artifact/location").(string)
	return strings.CutPrefix(location, blobs)
}

// held is the body that the database is to hold for the record, if there is one: a report's message, a
// binding's result once there is one, evidence only where its location says so.
func (r row) held() (a Artifact, ok bool) {
	if r.Kind == "attempt_binding" {
		a = artifact(at(r.value, "result"))
		a.Location = blobs + a.Digest
		return a, a.Digest != ""
	}
	if r.Kind == "attempt_report" {
		a = artifact(at(r.value, "message"))
		a.Location = blobs + a.Digest
		return a, true
	}
	_, ok = r.inline()
	return artifact(at(r.value, "artifact")), ok
}

// current writes the record's current row and its links, in place of the previous revision's.
func (r row) current(exec func(string, ...any) error) error {
	k := recordKinds[r.Kind]
	names, values, set := []string{"id", "revision"}, []any{r.ID, r.Revision}, []string{"revision = excluded.revision"}
	add := func(name string, value any) {
		names, values, set = append(names, name), append(values, value), append(set, name+" = excluded."+name)
	}
	for _, c := range k.columns {
		add(c.name, at(r.value, c.path))
	}
	if d, ok := r.inline(); ok {
		add("inline_digest", d)
	}
	if err := exec(insert(cmp.Or(k.table, r.Kind), names)+" ON CONFLICT (id) DO UPDATE SET "+strings.Join(set, ", "), values...); err != nil {
		return err
	}
	for _, l := range k.links {
		if err := exec("DELETE FROM "+l.table+" WHERE "+l.owner+" = ?", r.ID); err != nil {
			return err
		}
		list, _ := at(r.value, l.list).([]any)
		for _, item := range list {
			names, values = []string{l.owner}, []any{r.ID}
			for _, c := range l.columns {
				add(c.name, at(item, c.path))
			}
			if err := exec(insert(l.table, names), values...); err != nil {
				return err
			}
		}
	}
	return nil
}

func insert(table string, names []string) string {
	return fmt.Sprintf("INSERT INTO %s (%s) VALUES (?%s)", table, strings.Join(names, ", "), strings.Repeat(", ?", len(names)-1))
}
