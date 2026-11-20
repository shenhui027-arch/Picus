package catalogtest

import (
	"slices"
	"testing"

	"picus/internal/catalog"
)

type doc struct{ Samples []int }

func samplesOf(d doc) []int { return d.Samples }

func TestRunSamplesChecksEverySample(t *testing.T) {
	var seen []int
	files := []catalog.File[doc]{{Name: "a.yaml", Value: doc{Samples: []int{1, 2}}}, {Name: "b.yaml", Value: doc{Samples: []int{3}}}}
	RunSamples(t, files, samplesOf, func(s int) error {
		seen = append(seen, s)
		return nil
	})
	if !slices.Equal(seen, []int{1, 2, 3}) {
		t.Fatalf("seen = %v", seen)
	}
}

func TestMissingReportsEmptyCatalogAndFilesWithoutSamples(t *testing.T) {
	if got := Missing[doc, int](nil, samplesOf); len(got) != 1 {
		t.Errorf("empty catalog = %v", got)
	}
	files := []catalog.File[doc]{{Name: "a.yaml", Value: doc{Samples: []int{1}}}, {Name: "empty.yaml"}}
	if got := Missing(files, samplesOf); !slices.Equal(got, []string{"empty.yaml：缺少 samples"}) {
		t.Errorf("missing = %v", got)
	}
}
