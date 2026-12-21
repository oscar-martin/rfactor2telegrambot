package livemap

import (
	"math"
	"testing"

	"github.com/llgcode/draw2d"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

func car(slot int, sector string, x, z float64) model.StandingDriverData {
	return model.StandingDriverData{SlotID: slot, Sector: sector, CarPosition: model.CarPosition{X: x, Z: z}}
}

func TestSectorLinesAreLearntFromCrossings(t *testing.T) {
	st := newSectorTracker()
	st.forTrack("Imola")
	// cars driving along x; sector 2 starts at x=1000, sector 3 at x=2000
	for slot, offset := range []float64{-7, -3, 1, 4, 9} {
		for x := 900.0 + offset; x < 2100; x += 16 {
			sector := "SECTOR1"
			switch {
			case x >= 2000:
				sector = "SECTOR3"
			case x >= 1000:
				sector = "SECTOR2"
			}
			st.update([]model.StandingDriverData{car(slot, sector, x, 50)})
		}
	}
	identity := &trackTransform{scale: 1, m: draw2d.NewIdentityMatrix()}
	lines := st.lines(identity)
	if len(lines) != 2 {
		t.Fatalf("lines %+v, want sectors 2 and 3", lines)
	}
	for _, l := range lines {
		want := map[int]float64{2: 1000, 3: 2000}[l.Sector]
		if math.Abs(l.X-want) > 8 || l.Y != 50 {
			t.Errorf("sector %d line at (%.1f, %.1f), want about (%.0f, 50)", l.Sector, l.X, l.Y, want)
		}
	}
}

func TestSectorJumpsAndPitsAreIgnored(t *testing.T) {
	st := newSectorTracker()
	st.update([]model.StandingDriverData{car(0, "SECTOR1", 0, 0)})
	st.update([]model.StandingDriverData{car(0, "SECTOR3", 10, 0)})  // skipped a sector
	st.update([]model.StandingDriverData{car(0, "SECTOR1", 900, 0)}) // teleport
	p := car(0, "SECTOR2", 905, 0)
	p.Pitting = true
	st.update([]model.StandingDriverData{p})
	for k, s := range st.samples {
		if len(s) > 0 {
			t.Errorf("line %d learnt from a jump: %v", k, s)
		}
	}
	if lines := st.lines(nil); lines != nil {
		t.Errorf("lines without a map: %v", lines)
	}
}

func TestSectorNumbers(t *testing.T) {
	for in, want := range map[string]int{"SECTOR1": 1, "sector2": 2, "SECTOR3": 3, "SECTOR0": 3, "": 0, "PIT": 0} {
		if got := sectorNumber(in); got != want {
			t.Errorf("sectorNumber(%q) = %d, want %d", in, got, want)
		}
	}
}
