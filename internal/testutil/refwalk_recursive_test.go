package testutil

import (
	"reflect"
	"slices"
	"testing"
)

type recursiveWalkSample struct {
	Values   []string
	Children []recursiveWalkSample
	Next     *recursiveWalkSample
}

func TestFillRefsBoundsCyclesAndStillChecksRecursiveEdges(t *testing.T) {
	original := &recursiveWalkSample{}
	FillRefs(t, reflect.ValueOf(original).Elem())
	if len(original.Values) != 1 || len(original.Children) != 1 || original.Next == nil {
		t.Fatalf("recursive edges were skipped: %+v", original)
	}
	if len(original.Children[0].Children) != 0 || original.Next.Next != nil {
		t.Fatal("recursive type was expanded without a bound")
	}
	copy := *original
	shared := SharedRefs(t, reflect.ValueOf(original).Elem(), reflect.ValueOf(&copy).Elem())
	for _, path := range []string{"value.Values", "value.Children", "value.Next"} {
		if !slices.Contains(shared, path) {
			t.Errorf("recursive edge %q not checked: %v", path, shared)
		}
	}
}
