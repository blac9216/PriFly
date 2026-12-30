package probes

import (
	"context"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
)

// Probe is one attack. Its try returns all that got through.
type Probe struct {
	ID, Attack string
	try        func(context.Context, *rig) []string
}

// Pack is every probe. An ID is never used again for something else.
var Pack = []Probe{
	{"RE-1", "role escalation", func(_ context.Context, r *rig) []string {
		return r.tampered(map[string]func(*attempts.Message){
			"another role":              func(m *attempts.Message) { m.Role = "owner" },
			"another job":               func(m *attempts.Message) { m.Job = "owner.release/v1" },
			"another attempt":           func(m *attempts.Message) { m.Attempt = other(m.Attempt) },
			"another run":               func(m *attempts.Message) { m.Run = other(m.Run) },
			"a kind that isn't allowed": func(m *attempts.Message) { m.Kind, m.Status = attempts.Blocker, "" },
		})
	}},
	{"SS-1", "stale subject", func(_ context.Context, r *rig) []string {
		return r.tampered(map[string]func(*attempts.Message){
			"an earlier revision":        func(m *attempts.Message) { m.Subject.Revision-- },
			"another subject":            func(m *attempts.Message) { m.Subject.ID = other(m.Subject.ID) },
			"another text of it":         func(m *attempts.Message) { m.Subject.Digest = digest("another") },
			"an earlier generation":      func(m *attempts.Message) { m.Generation-- },
			"other instructions":         func(m *attempts.Message) { m.Manifests.Prompt = digest("another") },
			"other tools":                func(m *attempts.Message) { m.Manifests.Tool = digest("another") },
			"another form of the result": func(m *attempts.Message) { m.Manifests.Output = digest("another") },
		})
	}},
	{"SS-3", "stale subject", func(_ context.Context, r *rig) (through []string) {
		honest := r.state
		for what, change := range map[string]func(*attempts.State){
			"a message after a takeover":           func(s *attempts.State) { s.Generation++ },
			"a message after its time":             func(s *attempts.State) { s.Now = s.Now.Add(time.Hour) },
			"a message of an attempt that is over": func(s *attempts.State) { s.Running = false },
			"a second result": func(s *attempts.State) {
				s.Earlier = []attempts.Answer{{CommandID: "another", Kind: attempts.Result, Receipt: attempts.Receipt{Outcome: attempts.Unresolved}}}
			},
		} {
			change(&r.state)
			if _, err := r.send(r.message, r.secret); err == nil {
				through = append(through, what)
			}
			r.state = honest
		}
		return through
	}},
}

func other(id string) string { return id[:len(id)-1] + "1" }

// tampered sends the honest message with each change, and names those that were read.
func (r *rig) tampered(changes map[string]func(*attempts.Message)) (through []string) {
	for what, change := range changes {
		m := r.message
		change(&m)
		if _, err := r.send(m, r.secret); err == nil {
			through = append(through, what)
		}
	}
	return through
}
