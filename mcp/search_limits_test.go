package mcp

import (
	"strings"
	"testing"
)

func TestSearchPageFinalLimits(t *testing.T) {
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{strings.Repeat("x", 51199), true}, {strings.Repeat("x\n", 1999), true}, {strings.Repeat("я", 25600), true}, {strings.Repeat("я", 25600) + "x", false},
		{strings.Repeat("x\n", 2000), true}, {strings.Repeat("x\n", 2000) + "x", false},
	} {
		if searchPageFits([]ContentBlock{{Type: "text", Text: tc.text}}, nil, true) != tc.ok {
			t.Fatal(len(tc.text), tc.ok)
		}
	}
	c := searchCapture{extra: []ContentBlock{{Type: "resource_link", URI: "x"}}}
	if c.fits([]ContentBlock{{Type: "text", Text: strings.Repeat("a", 51199)}}, nil, true) {
		t.Fatal("missing URI or separator")
	}
	base := map[string]any{"data": ""}
	n := 200000 - encodedSize(ToolCallResult{StructuredContent: base})
	for _, compact := range []bool{true, false} {
		for _, delta := range []int{-1, 0, 1} {
			base["data"] = strings.Repeat("z", n+delta)
			if searchPageFits(nil, base, compact) != (delta <= 0) {
				t.Fatal(compact, n+delta)
			}
		}
	}
}
