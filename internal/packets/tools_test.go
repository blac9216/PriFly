package packets

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/prompts"
)

// rename gives the tool called from the name to, and takes it away if to is "".
func rename(given map[string]Input, from, to string) {
	for name, in := range maps.Clone(given) {
		if field, ok := strings.CutPrefix(name, "tools."+from+"."); ok {
			if delete(given, name); to != "" {
				given["tools."+to+"."+field] = in
			}
		}
	}
}

// lack names a tool of the category as unavailable.
func lack(given map[string]Input, tool, category string) {
	rename(given, tool, "")
	given["tools."+tool+".category"], given["tools."+tool+".purpose"] = Input{Text: category}, Input{Text: "x"}
	given["tools."+tool+".unavailable"] = Input{Empty: "not installed"}
}

func TestTools(t *testing.T) {
	for name, c := range map[string]struct {
		field  string
		want   Reason
		change func(given map[string]Input)
	}{
		"another job's category":        {"tools.tool_1.category", "undeclared", func(g map[string]Input) { g["tools.tool_1.category"] = Input{Text: "RepositoryWrite"} }},
		"no such category":              {"tools.tool_1.category", "undeclared", func(g map[string]Input) { g["tools.tool_1.category"] = Input{Text: "checkrun"} }},
		"neither required nor optional": {"tools.tool_1.need", "malformed", func(g map[string]Input) { g["tools.tool_1.need"] = Input{Text: "Required"} }},
		"a placeholder as the name":     {"an input whose name is not plain", "unresolved", func(g map[string]Input) { rename(g, "tool_1", "{{x}}") }},
		"no name":                       {"tools..category", "unresolved", func(g map[string]Input) { g["tools..category"] = Input{Text: "CheckRun"} }},
		"needed but absent":             {"tools.CheckRun", "missing", func(g map[string]Input) { rename(g, "tool_1", "") }},
		"needed but unavailable":        {"tools.CheckRun", "missing", func(g map[string]Input) { lack(g, "tool_1", "CheckRun") }},
		"unavailable for no reason": {"tools.extra.unavailable", "empty_without_reason", func(g map[string]Input) {
			lack(g, "extra", "CheckRun")
			g["tools.extra.unavailable"] = Input{Empty: " "}
		}},
		"unavailable, with a text": {"tools.extra.unavailable", "malformed", func(g map[string]Input) {
			lack(g, "extra", "CheckRun")
			g["tools.extra.unavailable"] = Input{Text: "x"}
		}},
		"unavailable, yet invocable":              {"tools.extra.invocation", "undeclared", func(g map[string]Input) { lack(g, "extra", "CheckRun"); g["tools.extra.invocation"] = Input{Text: "x"} }},
		"a reader that is no tool":                {"assignment.subject", "unresolved", func(g map[string]Input) { rename(g, "records", "record") }},
		"a report to no tool":                     {"io.result.destination", "unresolved", func(g map[string]Input) { g["io.result.destination"] = Input{Text: "tool_9"} }},
		"a report to a path that is not absolute": {"io.result.destination", "unresolved", func(g map[string]Input) { g["io.result.destination"] = Input{Text: "out/result"} }},
		"a report to an unavailable tool": {"io.result.destination", "unresolved", func(g map[string]Input) {
			lack(g, "extra", "CheckRun")
			g["io.result.destination"] = Input{Text: "extra"}
		}},
		"a report to a tool, and one unavailable": {"", "", func(g map[string]Input) {
			lack(g, "extra", "CheckRun")
			g["io.result.destination"] = Input{Text: "tool_2"}
		}},
		"two tools of one category": {"", "", func(g map[string]Input) {
			g["tools.tool_1.category"] = Input{Text: "ProjectRead"}
			g["tools.tool_0.category"] = Input{Text: "CheckRun"}
			whole := maps.Clone(g)
			rename(whole, "tool_1", "again")
			maps.Copy(g, whole)
		}},
	} {
		given := complete(t, reviewer)
		for name, in := range given { // so that every reader's reference is in one known place
			if len(in.References) > 0 && name != "assignment.subject" {
				given[name] = Input{References: []Reference{about(name, 1)}}
			}
		}
		if c.change(given); c.want != "" {
			t.Run(name, func(t *testing.T) { refusedField(t, reviewer, given, plenty, c.field, c.want) })
		} else if _, err := assembleFor(reviewer, given, plenty); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for who := range emptiable {
		given, first := complete(t, who), "session_registration"
		if j, err := prompts.ForJob(who); err == nil {
			first = j.Tools[0]
		}
		maps.DeleteFunc(given, func(n string, _ Input) bool { return strings.HasPrefix(n, "tools.") })
		refusedField(t, who, given, plenty, "tools."+first, "missing")
	}
	// Every route and every reader is a tool, wherever it stands.
	each(t, func(who, name string, given map[string]Input) {
		if strings.HasSuffix(name, ".destination") {
			for _, to := range []string{"not_given", "Records", "records ", "out/result", "./out", "/", "/out/", "/out/../x", "//out"} {
				given[name] = Input{Text: to}
				refusedField(t, who, given, plenty, name, "unresolved")
			}
			given[name] = Input{Text: "records"}
			if _, err := assembleFor(who, given, plenty); err != nil {
				t.Errorf("%s: %s to a tool: %v", who, name, err)
			}
		} else if refs := given[name].References; len(refs) > 0 {
			last := about(name, 0)
			last.Reader = "not_given"
			given[name] = Input{References: append(refs, last)}
			refusedField(t, who, given, plenty, name, "unresolved")
			lack(given, "not_given", given["tools.records.category"].Text)
			refusedField(t, who, given, plenty, name, "unresolved")
		}
	})
	for who := range emptiable {
		for _, name := range strings.Fields(pilotKinds + " ContextRead ProjectRead SourceRead ArtifactWrite RepositoryWrite CheckRun ScenarioRun Bash mcp__records-2__read") {
			given := complete(t, who)
			given["tools.records.exposed_name"] = Input{Text: name}
			if strings.HasSuffix(name, "Read") || strings.HasSuffix(name, "Write") || strings.HasSuffix(name, "Run") || who == pilot && strings.Contains(pilotKinds, name) {
				refusedField(t, who, given, plenty, "tools.records.exposed_name", "unresolved")
			} else if _, err := assembleFor(who, given, plenty); err != nil {
				t.Errorf("%s: a tool that is called by %s: %v", who, name, err)
			}
		}
	}
	for name, ok := range map[string]bool{strings.Repeat("a_1z", 10): true, strings.Repeat("a", 41): false, "Check": false, "check-run": false, "check run": false} {
		given := complete(t, reviewer)
		rename(given, "tool_1", name)
		if _, err := assembleFor(reviewer, given, plenty); (err == nil) != ok || err != nil && !strings.HasSuffix(err.Error(), ": unresolved") {
			t.Errorf("a tool called %s: %v", name, err)
		}
	}
	// Pilot may lack every kind of tool but the reader, and anyone many further tools, at once.
	for who := range emptiable {
		given, kinds := complete(t, who), strings.Fields(pilotKinds)
		markEmpty(given, who)
		if j, err := prompts.ForJob(who); err == nil {
			kinds = append(j.Tools, "ContextRead")
		}
		for i, kind := range kinds {
			for n := range 20 {
				lack(given, "spare_"+strconv.Itoa(n)+"_"+strconv.Itoa(i), kind)
			}
			if who == pilot && i < len(kinds)-1 {
				lack(given, toolFor(kinds, i), kind)
			}
		}
		everythingIsThere(t, who, given)
	}
}

// Every job has the tool for separate files exactly if its result contract asks for them.
func TestSeparateFiles(t *testing.T) {
	for _, job := range prompts.Jobs() {
		for _, files := range []bool{true, false} {
			for _, has := range []bool{true, false} {
				given := complete(t, job)
				j, _ := prompts.ForJob(job)
				if i := slices.Index(j.Tools, "ArtifactWrite"); i >= 0 {
					rename(given, "tool_"+strconv.Itoa(i), "")
				}
				want := map[bool]string{true: "packets: tools.ArtifactWrite: missing"}[files]
				if has {
					for name, in := range complete(t, job) {
						if field, ok := strings.CutPrefix(name, "tools.tool_0."); ok {
							given["tools.files."+field] = in
						}
					}
					given["tools.files.category"] = Input{Text: "ArtifactWrite"}
					want = map[bool]string{false: "packets: tools.files.category: undeclared"}[files]
				}
				got := ""
				if _, err := ForJob(inAttempt, job, given, records, plenty, files); err != nil {
					got = err.Error()
				}
				if got != want {
					t.Errorf("%s: asked for %v, there %v: %q, want %q", job, files, has, got, want)
				}
			}
		}
	}
}

// The names of categories in the instructions would be tools that nobody resolved.
func TestInstructionsAreResolved(t *testing.T) {
	for _, job := range prompts.Jobs() {
		j, _ := prompts.ForJob(job)
		if why := flaw(j.Shared.Body, j.Role.Body, j.Module.Body, prompts.ForPilot().Text.Body); why != "" {
			t.Errorf("a text of %s: %s", job, why)
		}
		for _, kind := range kindNames {
			if strings.Contains(j.Shared.Body+j.Role.Body+j.Module.Body+prompts.ForPilot().Text.Body, kind) {
				t.Errorf("a text of %s names %s", job, kind)
			}
		}
	}
}

// TestNoSecretGetsIn hands an attempt's secret in at every place that takes a value.
func TestNoSecretGetsIn(t *testing.T) {
	made, _ := attempts.Bind(attempts.Identity{}, time.Time{})
	secret := string(made.Bytes())
	each(t, func(who, name string, given map[string]Input) {
		whole := given[name]
		try := func(name string, in Input) {
			old, had := given[name]
			given[name] = in
			got, err := assembleFor(who, given, plenty)
			if err == nil || got.JSON != nil {
				t.Errorf("%s: %s took the secret", who, name)
			}
			for _, form := range []string{secret, strings.Trim(fmt.Sprintf("%q", secret), `"`), fmt.Sprintf("%x", secret)} {
				if strings.Contains(fmt.Sprint(err), form) {
					t.Errorf("%s: a refusal shows the secret", who)
				}
			}
			if delete(given, name); had {
				given[name] = old
			}
		}
		try(name, Input{Empty: secret})
		try(name, Input{Text: secret})
		try(name[:strings.LastIndex(name, ".")+1]+secret, whole)
		try(secret, whole)
		try("tools."+secret+".category", whole)
		if whole.Text != "" {
			return
		}
		for i := range 13 {
			r := about(name, i/11) // the last two are attached
			if i < 11 {
				r.Args["more"] = "x"
			}
			switch texts := []*string{&r.Kind, &r.ID, &r.Source, &r.Authority, &r.Scope, &r.Revision, &r.Commit, &r.Digest, &r.Reader}; {
			case i < len(texts):
				*texts[i] = secret
			case i == 9:
				r.Args["more"] = secret
			case i == 10:
				r.Args[secret] = "x"
			case i == 11:
				r.Attached.Bytes, r.Attached.Digest, r.Digest = []byte(secret), digestOf(secret), digestOf(secret)
			default:
				r.Attached.Digest = secret
			}
			try(name, Input{References: []Reference{r}})
		}
	})
}
