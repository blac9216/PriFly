package review

import (
	"github.com/blac9216/PriFly/internal/checklists"
	"github.com/blac9216/PriFly/internal/store"
)

// The checklists that every review of a candidate answers: "Implementation and independent review" in quality-rubrics.md, and
// both attack profiles. What doesn't apply gets NOT_APPLICABLE, with the reason.
var (
	rubrics = []string{"implementation-quality/v1", "review-inspection-quality/v1", "evidence-provenance-quality/v1", "security-engineering-quality/v1", "documentation-quality/v1"}
	attacks = []string{"candidate-probes/v1", "ai-code-traps/v1"}
)

// Checklists is every question of them, and the versions as an attempt's inputs name them.
func Checklists() (quality []Criterion, probes []Attack, versions []store.Ref, err error) {
	ask := func(attacks bool, names []string, one func(p checklists.Profile, id string)) {
		all, e := checklists.Of(attacks, names...)
		if e != nil {
			err = e
		}
		for _, p := range all {
			versions = append(versions, store.Ref{Kind: "rubric_profile", ID: p.ID(), Revision: 1})
			for _, q := range p.Questions {
				one(p, q.ID)
			}
		}
	}
	ask(false, rubrics, func(p checklists.Profile, id string) { quality = append(quality, Criterion{p.Name, p.Version, id}) })
	ask(true, attacks, func(p checklists.Profile, id string) {
		probes = append(probes, Attack{p.Name, p.Version, id, p.Version})
	})
	return quality, probes, versions, err
}

// Pages is every checklist version that a review answers, with its text.
func Pages() ([]checklists.Profile, error) {
	quality, err := checklists.Of(false, rubrics...)
	if err != nil {
		return nil, err
	}
	probes, err := checklists.Of(true, attacks...)
	return append(quality, probes...), err
}
