package servers

import (
	"testing"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

// sample is one standings message for a single driver.
func sample(slot, lapsCompleted int, kmh, lastLap, bestLap float64) []model.StandingDriverData {
	return []model.StandingDriverData{{
		SlotID:        slot,
		DriverName:    "Oscar Martin",
		LapsCompleted: lapsCompleted,
		LastLapTime:   lastLap,
		BestLapTime:   bestLap,
		CarVelocity:   model.CarVelocity{Velocity: kmh / 3.6},
	}}
}

func feed(s *Server, msgs ...[]model.StandingDriverData) model.StandingDriverData {
	var last model.LiveStandingData
	for _, m := range msgs {
		last, _ = s.fromMessageToLiveStandingData("S", "S", m)
	}
	return last.Drivers[0]
}

func near(a, b float64) bool { return a-b < 0.001 && b-a < 0.001 }

func TestTopSpeedIsStoredUnderTheLapItWasReached(t *testing.T) {
	s := NewServer("S", "http://x", "")
	d := feed(&s,
		sample(0, 0, 150, -1, -1), // lap 1
		sample(0, 0, 280, -1, -1),
		sample(0, 1, 120, 90, 90), // lap 2, lap 1 done in 90s
		sample(0, 1, 260, 90, 90),
		sample(0, 2, 100, 95, 90), // lap 3, lap 2 slower
	)
	if got := d.TopSpeedPerLap[1]; !near(got, 280) {
		t.Errorf("lap 1 top speed = %.1f, want 280", got)
	}
	if got := d.TopSpeedPerLap[2]; !near(got, 260) {
		t.Errorf("lap 2 top speed = %.1f, want 260", got)
	}
	if d.BestLap != 1 {
		t.Errorf("best lap = %d, want 1", d.BestLap)
	}
	// what the grid shows next to the best lap
	if got := d.TopSpeedPerLap[d.BestLap]; !near(got, 280) {
		t.Errorf("top speed of the best lap = %.1f, want 280", got)
	}
}

func TestStintHistoryShowsTheTopSpeedOfEachLap(t *testing.T) {
	s := NewServer("S", "http://x", "")
	feed(&s,
		sample(0, 0, 280, -1, -1),
		sample(0, 1, 260, 90, 90),
		sample(0, 2, 240, 95, 90),
	)
	history := map[string][]model.StandingHistoryDriverData{
		"0": {
			{DriverName: "Oscar Martin", TotalLaps: 0, LapTime: -1},
			{DriverName: "Oscar Martin", TotalLaps: 1, LapTime: 90},
			{DriverName: "Oscar Martin", TotalLaps: 2, LapTime: 95},
		},
	}
	h := s.fromMessageToLiveStandingHistoryData("S", "S", &history)
	laps := h.DriversData["Oscar Martin"]
	want := []float64{-1, 280, 260}
	for i, w := range want {
		if !near(laps[i].TopSpeed, w) {
			t.Errorf("history entry %d (lap %.0f): top speed %.1f, want %.1f", i, laps[i].TotalLaps, laps[i].TopSpeed, w)
		}
	}
}

func TestLapsKeepCountingWhenTheDriverRejoins(t *testing.T) {
	s := NewServer("S", "http://x", "")
	d := feed(&s,
		sample(3, 0, 200, -1, -1),  // stint 1: lap 1
		sample(3, 1, 210, 90, 90),  // lap 2
		sample(3, 2, 300, 91, 90),  // lap 3, left unfinished: does not count
		sample(11, 0, 220, -1, -1), // rejoins in slot 11: this is lap 3
		sample(11, 1, 230, 89, 89), // lap 4, best lap is lap 3
	)
	for lap, want := range map[int]float64{1: 200, 2: 210, 3: 220, 4: 230} {
		if got := d.TopSpeedPerLap[lap]; !near(got, want) {
			t.Errorf("lap %d top speed = %.1f, want %.1f", lap, got, want)
		}
	}
	if d.BestLap != 3 {
		t.Errorf("best lap = %d, want 3", d.BestLap)
	}

	// the history merges both stints in slot order, numerically: 3 before 11
	name := "Oscar Martin"
	history := map[string][]model.StandingHistoryDriverData{
		"11": {{DriverName: name, TotalLaps: 0}, {DriverName: name, TotalLaps: 1, LapTime: 89}},
		"3":  {{DriverName: name, TotalLaps: 0}, {DriverName: name, TotalLaps: 1, LapTime: 90}, {DriverName: name, TotalLaps: 2, LapTime: 91}},
	}
	h := s.fromMessageToLiveStandingHistoryData("S", "S", &history)
	laps := h.DriversData[name]
	last := laps[len(laps)-1]
	if last.TotalLaps != 3 || !near(last.LapTime, 89) || !near(last.TopSpeed, 220) {
		t.Errorf("last history entry = lap %.0f, %.0fs, %.1f km/h; want lap 3, 89s, 220 km/h", last.TotalLaps, last.LapTime, last.TopSpeed)
	}
}

func TestPublishedTopSpeedsAreACopy(t *testing.T) {
	s := NewServer("S", "http://x", "")
	d := feed(&s, sample(0, 0, 100, -1, -1))
	feed(&s, sample(0, 0, 300, -1, -1))
	if got := d.TopSpeedPerLap[1]; !near(got, 100) {
		t.Errorf("an already published value changed to %.1f: the map is shared with the reader", got)
	}
}
