package livemap

import (
	"testing"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

func lap(slot int, name string, s1, s2cum, lapTime float64, tops map[int]float64) model.StandingDriverData {
	return model.StandingDriverData{SlotID: slot, DriverName: name, Position: slot + 1,
		LastSectorTime1: s1, LastSectorTime2: s2cum, LastLapTime: lapTime, TopSpeedPerLap: tops}
}

func TestRecordsColourPersonalAndSessionBests(t *testing.T) {
	r := newRecords()
	r.startSession("Imola/RACE1")
	// lap 1: A is faster in S1 and S3, B in S2
	r.update([]model.StandingDriverData{
		lap(0, "A", 30, 62, 95, map[int]float64{1: 280.4}),
		lap(1, "B", 31, 62.5, 97, map[int]float64{1: 283.6}),
	})
	// lap 2: A is slower everywhere; B improves S1 only
	now := []model.StandingDriverData{
		lap(0, "A", 30.5, 63, 96, map[int]float64{1: 280.4, 2: 279}),
		lap(1, "B", 30.8, 62.8, 98, map[int]float64{1: 283.6, 2: 282}),
	}
	r.update(now)

	f := frame{Running: true, Cars: []frameCar{{ID: 0, Name: "A"}, {ID: 1, Name: "B"}}}
	r.apply(&f, now)

	if got, want := f.Bests.Sectors, [3]float64{30, 31.5, 33}; got != want {
		t.Errorf("session best sectors %v, want %v", got, want)
	}
	if f.Bests.Top != 284 {
		t.Errorf("session top speed %.0f, want 284", f.Bests.Top)
	}
	a, b := f.Cars[0], f.Cars[1]
	if a.LastSectors != [3]float64{30.5, 32.5, 33} {
		t.Errorf("A last sectors %v: rFactor sends them cumulative", a.LastSectors)
	}
	if a.BestSectors != [3]float64{30, 32, 33} || b.BestSectors != [3]float64{30.8, 31.5, 34.5} {
		t.Errorf("personal bests A %v, B %v", a.BestSectors, b.BestSectors)
	}
	if a.TopSpeed != 280 || b.TopSpeed != 284 {
		t.Errorf("top speeds A %.0f, B %.0f", a.TopSpeed, b.TopSpeed)
	}

	// a new session forgets the records
	r.startSession("Imola/RACE2")
	f = frame{Running: true, Cars: []frameCar{{ID: 0, Name: "A"}}}
	r.apply(&f, nil)
	if f.Bests.Top != 0 || f.Cars[0].TopSpeed != 0 {
		t.Errorf("records survived the session change: %+v", f.Bests)
	}
}

func TestUnknownSectorsStayEmpty(t *testing.T) {
	r := newRecords()
	// out lap: no times yet
	d := lap(0, "A", -1, -1, -1, nil)
	r.update([]model.StandingDriverData{d})
	f := frame{Running: true, Cars: []frameCar{{ID: 0, Name: "A"}}}
	r.apply(&f, []model.StandingDriverData{d})
	if f.Cars[0].LastSectors != [3]float64{} || f.Bests.Sectors != [3]float64{} {
		t.Errorf("sectors invented: %v / %v", f.Cars[0].LastSectors, f.Bests.Sectors)
	}
}
