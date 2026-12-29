package packets

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

var toolName = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// kindNames holds the categories in worker-prompts.md, none of which is the name of a tool.
var kindNames = words("ContextRead ProjectRead SourceRead ArtifactWrite RepositoryWrite CheckRun ScenarioRun")

// addTools declares the fields of every tool in given.
func addTools(declared map[string]rule, given map[string]Input) error {
	for _, name := range slices.Sorted(maps.Keys(given)) {
		rest, ok := strings.CutPrefix(name, "tools.")
		if !ok {
			continue
		}
		tool, _, _ := strings.Cut(rest, ".")
		if !toolName.MatchString(tool) {
			return refuse(name, Unresolved)
		}
		if _, lacks := given["tools."+tool+".unavailable"]; lacks {
			add(declared, "tools."+tool, "", "category purpose", "")
			declared["tools."+tool+".unavailable"] = rule{"", true}
		} else {
			add(declared, "tools."+tool, "input output", "category exposed_name need purpose effects invocation errors", "")
		}
	}
	return nil
}

// checkTools refuses a category that no tool has, a tool of another category, one called by
// the name of a category, and one that is neither required nor optional. Every reader, and
// every report's destination that is not an exact absolute path, must be a tool.
func checkTools(fields map[string]ResolvedInput, categories []string, needed bool) error {
	exists := func(tool string) bool { return fields["tools."+tool+".exposed_name"].Text != "" }
	names, found := slices.Sorted(maps.Keys(fields)), map[string]bool{}
	for _, name := range names {
		tool, ok := strings.CutPrefix(name, "tools.")
		if !ok {
			continue
		}
		tool, field, _ := strings.Cut(tool, ".")
		switch text := fields[name].Text; {
		case field == "category" && !slices.Contains(categories, text):
			return refuse(name, Undeclared)
		case field == "category" && (exists(tool) || !needed):
			found[text] = true
		case field == "exposed_name" && (slices.Contains(kindNames, text) || slices.Contains(categories, text)):
			return refuse(name, Unresolved)
		case field == "need" && text != "required" && text != "optional":
			return refuse(name, Malformed)
		}
	}
	for _, category := range categories {
		if !found[category] {
			return &Refusal{"tools." + category, Missing}
		}
	}
	for _, name := range names {
		to := fields[name].Text
		exact := path.IsAbs(to) && path.Clean(to) == to && to != "/"
		if strings.HasSuffix(name, ".destination") && !exact && !exists(to) {
			return refuse(name, Unresolved)
		}
		for _, r := range fields[name].References {
			if r.Reader != "" && !exists(r.Reader) {
				return refuse(name, Unresolved)
			}
		}
	}
	return nil
}
