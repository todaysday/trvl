package cars

import (
	"slices"
	"testing"
)

func TestProviderNormalizationDoesNotRepeatQueries(t *testing.T) {
	if got := normalizedProviders([]string{"SKYSCANNER,other", " Skyscanner ", "OTHER"}); !slices.Equal(got, []string{"skyscanner", "other"}) {
		t.Fatal(got)
	}
}
