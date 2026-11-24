package investeval

import (
	"reflect"
	"testing"
)

func TestLibrarySeedIsReproducible(t *testing.T) {
	s := Scenario{Source: SourceSim, Sim: &SimSpec{Class: "c01", Seed: 1, End: SimEnd}}
	a, err := WithLibrary(s, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := WithLibrary(s, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Library, b.Library) || !reflect.DeepEqual(a.Topology, b.Topology) {
		t.Fatal("same seed produced different library or topology")
	}
}

func TestDrillLibrariesKeepRetrievalBaseline(t *testing.T) {
	drills, err := Drills()
	if err != nil {
		t.Fatal(err)
	}
	for i := range drills[:14] {
		drills[i], err = WithLibrary(drills[i], 1)
		if err != nil {
			t.Fatal(err)
		}
	}
	scores, err := MeasureHistory(drills[:7])
	if err != nil {
		t.Fatal(err)
	}
	before, after := scores["all"][0], scores["all"][1]
	if after.Top3 < before.Top3 || after.Misled > before.Misled || after.Empty != after.Unrelated {
		t.Fatalf("before %+v, after %+v", before, after)
	}
}
