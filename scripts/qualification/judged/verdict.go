// Package judged holds what the judges of the live tests have alike: a verdict with its reasons, and how a file of evidence is
// read. A judge asks nobody, and works out each verdict from what was observed, never from one that the evidence brings along.
package judged

import (
	"fmt"
	"slices"
)

// Verdict is a judgement with its reasons.
type Verdict struct {
	Is      string   `json:"is"` // PASS, FAIL or UNKNOWN
	Reasons []string `json:"reasons,omitempty"`
}

const (
	Pass    = "PASS"
	Fail    = "FAIL"
	Unknown = "UNKNOWN"
)

// No and Unsure add a reason if is. A FAIL stays one, whatever else is unknown.
func (v *Verdict) No(is bool, format string, args ...any) {
	if is {
		v.Is, v.Reasons = Fail, append(v.Reasons, fmt.Sprintf(format, args...))
	}
}

func (v *Verdict) Unsure(is bool, format string, args ...any) {
	if is {
		if why := Unknown + ": " + fmt.Sprintf(format, args...); !slices.Contains(v.Reasons, why) {
			v.Reasons = append(v.Reasons, why)
		}
		if v.Is == Pass {
			v.Is = Unknown
		}
	}
}
