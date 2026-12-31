package attention

import (
	"fmt"
	"strings"
	"text/template"
)

// fixed is one of Factory's own templates. Its texts name the facts that they need, and change only with its version.
type fixed struct {
	version int64
	source  string
	parts   map[string]string // the parts that it writes. The others stay missing until somebody writes them
}

// templates are Factory's words for a problem that nobody has written a question for. A condition with words of its
// own adds its template here.
var templates = map[string]fixed{
	"factory_check": {1, "FACTORY_CHECK", map[string]string{"what_happened": "PriFly's own checks found this: {{.found}}"}},
	"worker_result": {1, "WORKER_RESULT", map[string]string{"what_happened": "A Worker's result reports this, in the Worker's own words: {{printf \"%q\" .words}}"}},
	"work_stopped":  {1, "WORKER_RESULT", map[string]string{"what_happened": "This work has stopped. {{.reason}}\nWhat lets it go on: {{.clears}}"}},
	"unknown_producer": {1, "FACTORY_CHECK", map[string]string{
		"what_happened":  "The package {{.package}} can't be confirmed, because it isn't known who made it: {{.missing}}.",
		"why_it_matters": "A review counts only if somebody else than the package's maker did it, and PriFly can't check that now."}},
	"package_refused": {1, "FACTORY_CHECK", map[string]string{
		"what_happened":  "The package {{.package}} was imported, and can't be confirmed: {{.missing}}.",
		"why_it_matters": "PriFly doesn't ask you to confirm it, so none of its work starts until this has changed."}},
	"owner_gate": {1, "OWNER_GATE", map[string]string{
		"needed":        "Your direction on this decision: {{.decision}}\nThis is not an approval. If a package has to be confirmed, one confirmation follows when it is ready.",
		"what_happened": "PriFly has reached, or will reach, a decision that is yours alone: {{.decision}}"}},
}

// write fills in the template with facts. Its parts name it as their author.
func write(name string, facts map[string]string, evidence []Ref) (fixed, Author, Parts, error) {
	t, known := templates[name]
	if !known {
		return t, Author{}, nil, fmt.Errorf("no template %q", name)
	}
	for fact, text := range facts {
		if strings.TrimSpace(text) == "" {
			return t, Author{}, nil, fmt.Errorf("the fact %q of template %s: %w", fact, name, ErrBlank)
		}
	}
	by, parts := Author{Template: name, Version: t.version}, Parts{}
	for part, text := range t.parts {
		var b strings.Builder
		if err := template.Must(template.New(name).Option("missingkey=error").Parse(text)).Execute(&b, facts); err != nil {
			return t, Author{}, nil, err
		}
		if part == "what_happened" {
			parts[part] = Part{Author: by, Facts: b.String(), Evidence: append([]Ref{}, evidence...)}
		} else {
			parts[part] = Part{Author: by, Text: b.String()}
		}
	}
	return t, by, parts, nil
}
