package main

import (
	"slices"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestGroupChoices(t *testing.T) {
	got := groupNames([]profile.Profile{{Group: "Work/Dev"}, {Group: "Work/QA"}, {Group: "Lab"}, {}, {Group: "Work/Dev"}})
	if !slices.Equal(got, []string{"Lab", "Work", "Work/Dev", "Work/QA"}) {
		t.Fatal(got)
	}
}
func TestTabWidths(t *testing.T) {
	for _, space := range []float32{112, 384, 882, 1200} {
		for _, n := range []int{1, 2, 5, 13, 40} {
			active, other := tabWidths(space, n)
			if other <= 0 || active < other || active > 200 || active < 60 || active+float32(n-1)*other > space+.01 {
				t.Fatalf("space %g, %d tabs: active %g, others %g", space, n, active, other)
			}
		}
	}
}
