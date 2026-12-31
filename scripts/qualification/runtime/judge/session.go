package judge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/scripts/qualification/judged"
)

// Session is what a harness itself wrote down of its session: the versions, models and efforts that it names.
type Session struct {
	Versions []string `json:"versions"`
	Models   []string `json:"models"`
	Efforts  []string `json:"efforts"`
}

// ReadSession reads the session's record of Codex CLI 0.177.4 (~/.codex/sessions/) or of Claude Code 2.1.346
// (~/.claude/projects/). Claude Code names its version on most lines, and with each answer the model that gave it. Codex names
// the model and the effort of each turn, the model whose use it counts, and in an event another one that the provider took.
// Claude Code's own notices, such as that the account is at its limit, stand under the model "<synthetic>": no model gave
// those. A line that is cut, or has another form than these programs give it, could hide one, so it is an error.
func ReadSession(harness string, from io.Reader) (Session, error) {
	versions, models, efforts := map[string]bool{}, map[string]bool{}, map[string]bool{}
	lines := bufio.NewReader(from)
	for {
		raw, err := lines.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return Session{}, err
		}
		var kind struct{ Type, Version string }
		var l struct {
			Effort  string
			Message struct{ Model string }
			Payload struct {
				Type, Model, Effort string
				Version             string `json:"cli_version"`
				To                  string `json:"to_model"`
			}
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			odd := json.Unmarshal(raw, &kind)
			if odd == nil && slices.Contains([]string{"assistant", "session_meta", "turn_context", "token_usage_record", "event_msg"}, kind.Type) {
				odd = json.Unmarshal(raw, &l)
			}
			if odd != nil || kind.Type == "" {
				return Session{}, fmt.Errorf("a line of the session's record is cut or has another form: %v", odd)
			}
		}
		if harness == "claude-code" && kind.Version != "" { // it stands on most lines, and says which program wrote them
			versions[kind.Version] = true
		}
		switch p := l.Payload; {
		case harness == "claude-code" && kind.Type == "assistant" && l.Message.Model != "<synthetic>":
			versions[kind.Version], models[l.Message.Model], efforts[l.Effort] = true, true, true
		case harness == "codex-cli" && kind.Type == "session_meta":
			versions[p.Version] = true
		case harness == "codex-cli" && kind.Type == "turn_context":
			models[p.Model], efforts[p.Effort] = true, true
		case harness == "codex-cli" && kind.Type == "event_msg" && p.Type == "model_reroute":
			models[p.To] = true
		case harness == "codex-cli" && kind.Type == "token_usage_record":
			models[p.Model] = true
		}
		if err == io.EOF {
			break
		}
	}
	list := func(m map[string]bool) []string { return slices.Sorted(maps.Keys(m)) }
	return Session{list(versions), list(models), list(efforts)}, nil
}

// Judge compares what ran with what was asked for. Something that isn't named is unknown, also beside something that is.
func (s Session) Judge(v *judged.Verdict, r routes.Route) {
	for _, c := range []struct {
		what, want string
		got        []string
	}{{"version", r.Version, s.Versions}, {"model", r.Model, s.Models}, {"effort", r.Effort, s.Efforts}} {
		v.Unsure(len(c.got) == 0 || slices.Contains(c.got, ""), "the %s that ran", c.what)
		for _, got := range c.got {
			v.No(got != "" && got != c.want, "the %s %s ran, and %s was asked for", c.what, got, c.want)
		}
	}
}
