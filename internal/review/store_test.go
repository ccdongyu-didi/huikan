package review

import "testing"

func TestPatchSemantics(t *testing.T) {
	empty, invalid := "", "D"
	for _, p := range []Patch{{}, {Rating: &invalid}, {Rating: &empty, Tags: []Tag{{Kind: "repeat", Name: "  "}}}} {
		if _, err := p.Normalize(); err == nil {
			t.Fatal("accepted invalid patch", p)
		}
	}
	rating, err := (Patch{Rating: &empty}).Normalize()
	if err != nil || rating.rating == nil || *rating.rating != "" || rating.Tags() != nil {
		t.Fatal("rating clear must preserve tags", err)
	}
	tags, err := (Patch{Tags: []Tag{}}).Normalize()
	if err != nil || tags.rating != nil || tags.Tags() == nil || len(tags.Tags()) != 0 {
		t.Fatal("tag clear must preserve rating", err)
	}
	if ReferenceFor("lot1", "c") != ReferenceFor("lot2", "c") || ReferenceFor("c", "") == ReferenceFor("lot1", "c") {
		t.Fatal("incorrect review identity")
	}
}
