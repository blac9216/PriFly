package bundle

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// TestProfilesAreTheInventory pins profiles to the profile headings of
// quality-rubrics.md, so neither closed set moves alone.
func TestProfilesAreTheInventory(t *testing.T) {
	doc, err := os.ReadFile("../../docs/reference/quality-rubrics.md")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, m := range regexp.MustCompile("(?m)^### .* — `([^`]+)`$").FindAllSubmatch(doc, -1) {
		want = append(want, string(m[1]))
	}
	if len(want) == 0 || !slices.Equal(profiles, want) {
		t.Errorf("profiles = %q, want the headings %q", profiles, want)
	}
}
