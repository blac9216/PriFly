// Package reference holds the approved checklists, as the documents have them. There is no second copy.
package reference

import "embed"

//go:embed quality-rubrics.md attack-profiles.md
var Files embed.FS
