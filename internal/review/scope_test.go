package review

import "testing"

func TestTagIdentityIncludesKind(t *testing.T) {
	tags, err := NormalizeTags([]Tag{{"improve", "  Exit  timing "}, {"improve", "exit Timing"}, {"repeat", "exit timing"}})
	if err != nil || len(tags) != 2 || tags[0].Name != "Exit timing" || tags[1].Kind != "repeat" {
		t.Fatal(tags, err)
	}
}
