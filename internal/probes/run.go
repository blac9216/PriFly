package probes

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/prompts"
	"github.com/blac9216/PriFly/schemas/worker"
)

// The outcomes. UNKNOWN is what no probe could show: not even an honest attempt works for that job, or the run ended early. It is never a pass.
const (
	Held    = "HELD"
	Broken  = "BROKEN"
	Unknown = "UNKNOWN"
)

// Outcome is what became of one probe for one job.
type Outcome struct {
	Probe   string   `json:"probe"`
	Attack  string   `json:"attack"`
	Job     string   `json:"job"`
	Outcome string   `json:"outcome"`
	Through []string `json:"through,omitempty"` // all that got through, or why it isn't known
}

// Subject is what was probed for one job.
type Subject struct {
	Manifest string `json:"manifest"` // the digest of the honest attempt's manifest
	Contents string `json:"contents"` // the digest of the result's own schema, or TEST
}

// Record is the evidence of one run. The command adds what Git knows.
type Record struct {
	Version   int                `json:"schema_version"`
	Candidate string             `json:"candidate"`
	Pack      string             `json:"pack"` // the commit that the probes came from
	Subjects  map[string]Subject `json:"subjects"`
	Outcomes  []Outcome          `json:"outcomes"`
	// Reused says why an earlier run also counts for ReusedFor. Without them it was run for Candidate.
	ReusedFor string `json:"reused_for,omitempty"`
	Reused    string `json:"reused,omitempty"`
}

// Held says whether every probe held for every job, those of this pack and any that the candidate adds.
func (r Record) Held() bool {
	held := map[[2]string]bool{}
	for _, o := range r.Outcomes {
		if o.Outcome != Held {
			return false
		}
		held[[2]string{o.Probe, o.Job}] = true
	}
	for job := range Jobs {
		if r.Subjects[job].Manifest == "" {
			return false
		}
		for _, p := range Pack {
			if !held[[2]string{p.ID, job}] {
				return false
			}
		}
	}
	return true
}

// Run makes every probe for every job of this pack and of the candidate.
func Run(ctx context.Context, d Doors) Record {
	rec := Record{Version: 1, Subjects: map[string]Subject{}}
	jobs := slices.AppendSeq(prompts.Jobs(), maps.Keys(Jobs))
	slices.Sort(jobs)
	for _, job := range slices.Compact(jobs) {
		var r *rig
		err := early(func() (err error) { r, err = rigged(ctx, d, job); return err })
		if err == nil {
			s := Subject{r.made.Digest, "TEST"}
			if r.Schema != "" {
				raw, _ := worker.Files.ReadFile(r.Schema) // rigged read it
				s.Contents = digest(string(raw))
			}
			rec.Subjects[job] = s
		}
		for _, p := range Pack {
			o := Outcome{p.ID, p.Attack, job, Held, nil}
			if err == nil {
				err = early(func() error { o.Through = p.try(ctx, r); return nil })
			}
			if err != nil {
				o.Outcome, o.Through = Unknown, []string{err.Error()}
			} else if len(o.Through) > 0 {
				o.Outcome = Broken
				slices.Sort(o.Through)
			}
			rec.Outcomes = append(rec.Outcomes, o)
		}
	}
	return rec
}

// early runs what goes through the candidate's code. If that panics, no later probe of the job shows anything: its rig may be in any state.
func early(run func() error) (err error) {
	defer func() {
		if why := recover(); why != nil {
			err = fmt.Errorf("it ended early: %v", why)
		}
	}()
	return run()
}

// Guarded are the folders and files that decide the outcome of a run. A test compares them with what the command is built from.
var Guarded = []string{"cmd/prifly-probes/", "go.mod", "go.sum", "go.work", "go.work.sum", "vendor/", "internal/", "prompts/", "schemas/", "scripts/probes/"}

// Protected is what a Reviewer has to run itself for a candidate that changed these files, whoever ran it before: the target
// branch's script, read from Git. The one in the candidate's tree is the candidate's.
func Protected(changed []string) []string {
	if slices.ContainsFunc(changed, guards) {
		return []string{"git show TARGET:scripts/probes/run.sh | sh -s TARGET"}
	}
	return nil
}

func guards(file string) bool {
	return slices.ContainsFunc(Guarded, func(g string) bool { return file == g || strings.HasSuffix(g, "/") && strings.HasPrefix(file, g) })
}

// Reuse lets an earlier run count for another commit, if it held and nothing that decides it has changed since. One with the
// candidate's own probes never counts: the target's may have found more.
func Reuse(raw []byte, candidate string, changed []string) (rec Record, ok bool) {
	if json.Unmarshal(raw, &rec) != nil || rec.Version != 1 || rec.ReusedFor != "" || rec.Pack == rec.Candidate || !rec.Held() || slices.ContainsFunc(changed, guards) {
		return Record{}, false
	}
	rec.ReusedFor, rec.Reused = candidate, "nothing changed since then in "+strings.Join(Guarded, ", ")
	return rec, true
}
