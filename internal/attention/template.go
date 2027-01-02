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
	offered []Option          // if any, with what each costs. The first is recommended, for its Reason
}

// templates are Factory's words for a problem that nobody has written a question for. A condition with words of its
// own adds its template here.
var templates = map[string]fixed{
	"held_upload": {version: 1, source: "FACTORY_CHECK", parts: map[string]string{
		"needed":         "Say if PriFly may try to save this file again.",
		"background":     "Each file that a command needs is saved in your storage first. PriFly tries it a fixed number of times, and stops at once after an answer that is final, such as a refused key.",
		"what_happened":  "PriFly sent file {{.digest}} {{.sends}} times since it started, and stopped: {{.why}}",
		"why_it_matters": "Every command that needs this file waits. The others go on.",
	}, offered: []Option{
		{Option: "Allow another try", Consequence: "PriFly tries again, up to 16 times. If that fails, it asks again.", Reason: "It helps once the storage works and accepts PriFly's key.", Cost: "Up to 16 times the file's size in uploads.", Undo: "No, but nothing is overwritten."},
		{Option: "Leave it held", Consequence: "The commands that need the file keep waiting.", Cost: "Nothing.", Undo: "Yes. You can allow it later."}}},
	"other_bytes": {version: 1, source: "FACTORY_CHECK", parts: map[string]string{
		"needed":         "Find out who wrote other content under a name that is PriFly's. Then say if PriFly may try again.",
		"background":     "A file in your storage is named after its own content, so nothing else may be there.",
		"what_happened":  "Under the name of file {{.digest}} there is something else. PriFly neither accepts nor overwrites it. {{.damage}} The cause: {{.why}}",
		"why_it_matters": "Every command that needs this file waits, and somebody else may have changed your storage.",
	}, offered: []Option{
		{Option: "Leave it held", Consequence: "The commands that need the file keep waiting while you look at the storage.", Reason: "Another try finds the same content until you have removed it.", Cost: "Nothing.", Undo: "Yes. You can allow it later."},
		{Option: "Allow another try", Consequence: "PriFly tries again. If the other content is still there, it asks again.", Cost: "Up to 16 times the file's size in uploads.", Undo: "No, but nothing is overwritten."}}},
	"factory_check": {version: 1, source: "FACTORY_CHECK", parts: map[string]string{"what_happened": "PriFly's own checks found this: {{.found}}"}},
	"worker_result": {version: 1, source: "WORKER_RESULT", parts: map[string]string{"what_happened": "A Worker's result reports this, in the Worker's own words: {{printf \"%q\" .words}}"}},
	"work_stopped":  {version: 1, source: "WORKER_RESULT", parts: map[string]string{"what_happened": "This work has stopped. {{.reason}}\nWhat lets it go on: {{.clears}}"}},
	"unknown_producer": {version: 1, source: "FACTORY_CHECK", parts: map[string]string{
		"what_happened":  "The package {{.package}} can't be confirmed, because it isn't known who made it: {{.missing}}.",
		"why_it_matters": "A review counts only if somebody else than the package's maker did it, and PriFly can't check that now."}},
	"package_refused": {version: 1, source: "FACTORY_CHECK", parts: map[string]string{
		"what_happened":  "The package {{.package}} was imported, and can't be confirmed: {{.missing}}.",
		"why_it_matters": "PriFly doesn't ask you to confirm it, so none of its work starts until this has changed."}},
	"owner_gate": {version: 1, source: "OWNER_GATE", parts: map[string]string{
		"needed":        "Your direction on this decision: {{.decision}}\nThis is not an approval. If a package has to be confirmed, one confirmation follows when it is ready.",
		"what_happened": "PriFly has reached, or will reach, a decision that is yours alone: {{.decision}}"}},
	"provider_outcome": {version: 1, source: "FACTORY_CHECK", parts: map[string]string{
		"what_happened":  "PriFly sent a change to {{.target}}: {{.change}}. It may have been carried out, but {{.why}}",
		"why_it_matters": "PriFly sends nothing more for {{.place}} until this is known, because it could do the same thing twice."}},
	"provider_stopped": {version: 1, source: "FACTORY_CHECK", parts: map[string]string{
		"what_happened":  "PriFly has stopped trying to bring a result of {{.item}} to {{.place}}. Why it failed:{{.why}}",
		"why_it_matters": "This Work Item waits until this result can be sent after all, or a later one replaces it."}},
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
	if len(t.offered) > 0 {
		options, cost := Part{Author: by, Recommendation: Option{Option: t.offered[0].Option, Reason: t.offered[0].Reason}}, Part{Author: by}
		for _, o := range t.offered {
			options.Offered = append(options.Offered, Option{Option: o.Option, Consequence: o.Consequence})
			cost.Options = append(cost.Options, Option{Option: o.Option, Cost: o.Cost, Undo: o.Undo})
		}
		parts["options"], parts["cost"] = options, cost
	}
	return t, by, parts, nil
}
