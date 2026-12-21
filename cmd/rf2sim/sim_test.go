package main

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/layout"
)

func testSim(t *testing.T, sessions []string, length float64) *sim {
	t.Helper()
	var aiw layout.AIW
	if err := json.Unmarshal(imola, &aiw); err != nil {
		t.Fatal(err)
	}
	tr, err := newTrack(aiw)
	if err != nil {
		t.Fatal(err)
	}
	return newSim(config{ServerName: "Sim", TrackID: "sim-imola", TrackName: "Imola", Sessions: sessions,
		Length: length, BaseLap: 95, Drivers: 6, Seed: 1}, tr)
}

func runFor(s *sim, seconds float64) {
	for t := 0.0; t < seconds; t += 0.25 {
		s.step(0.25)
	}
}

func TestTrackSpeedProfileIsRealistic(t *testing.T) {
	s := testSim(t, []string{"PRACTICE1"}, 3600)
	top := s.vmax * 3.6
	if top < 220 || top > 340 {
		t.Errorf("top speed %.0f km/h, want a plausible value", top)
	}
	slowest := 1.0
	for _, v := range s.tr.speed {
		slowest = math.Min(slowest, v)
	}
	if slowest > 0.6 {
		t.Errorf("slowest corner at %.0f%% of top speed: the profile has no corners", slowest*100)
	}
}

func TestLapsSectorsAndHistoryAgree(t *testing.T) {
	s := testSim(t, []string{"RACE1"}, 3600)
	runFor(s, 5*95)

	bySlot := map[int]int{}
	for _, d := range s.standings() {
		bySlot[d.SlotID] = d.LapsCompleted
		if d.DriverName == s.drivers[2].name {
			continue // rejoined: counts its laps from zero again
		}
		if d.LapsCompleted < 3 {
			t.Fatalf("%s completed %d laps in 5 lap times", d.DriverName, d.LapsCompleted)
		}
		if d.BestLapTime < 95 || d.BestLapTime > 110 {
			t.Errorf("%s best lap %.2f s, want about 95-110", d.DriverName, d.BestLapTime)
		}
		if !(0 < d.LastSectorTime1 && d.LastSectorTime1 < d.LastSectorTime2 && d.LastSectorTime2 < d.LastLapTime) {
			t.Errorf("%s sectors %.2f / %.2f / lap %.2f are not cumulative", d.DriverName, d.LastSectorTime1, d.LastSectorTime2, d.LastLapTime)
		}
	}
	for slot, entries := range s.history() {
		if entries[0].TotalLaps != 0 || entries[0].LapTime != -1 {
			t.Errorf("slot %s: the first entry must be the start, with no lap", slot)
		}
		laps, online := bySlot[entries[0].SlotID]
		if !online {
			continue // a slot left behind by the rejoining driver
		}
		last := entries[len(entries)-1]
		if int(last.TotalLaps) != laps || len(entries) != laps+1 {
			t.Errorf("slot %s: history has %d laps, standings %d", slot, int(last.TotalLaps), laps)
		}
	}
}

func TestRaceOrderFollowsTheTrack(t *testing.T) {
	s := testSim(t, []string{"RACE1"}, 3600)
	runFor(s, 3*95+30)
	st := s.standings()
	L := s.tr.length
	for i := 1; i < len(st); i++ {
		a := float64(st[i-1].LapsCompleted) + st[i-1].LapDistance/L
		b := float64(st[i].LapsCompleted) + st[i].LapDistance/L
		// the rejoining driver counts earlier laps too, so compare totals
		if st[i].DriverName == s.drivers[2].name || st[i-1].DriverName == s.drivers[2].name {
			continue
		}
		if a < b {
			t.Errorf("P%d %s is behind P%d %s on track", st[i-1].Position, st[i-1].DriverName, st[i].Position, st[i].DriverName)
		}
		if st[i].TimeBehindLeader <= 0 {
			t.Errorf("P%d has no gap to the leader", st[i].Position)
		}
	}
}

func TestADriverLeavesAndRejoinsInANewSlot(t *testing.T) {
	s := testSim(t, []string{"PRACTICE1"}, 3600)
	dr := s.drivers[2]
	runFor(s, 12*95)
	if len(dr.stints) != 2 {
		t.Fatalf("the driver has %d stints, want 2", len(dr.stints))
	}
	if dr.stints[1].slot < firstRejoinSlot {
		t.Errorf("rejoined in slot %d, want a new slot from %d", dr.stints[1].slot, firstRejoinSlot)
	}
	if dr.lapsBefore != leaveAfter {
		t.Errorf("laps before rejoining = %d, want %d", dr.lapsBefore, leaveAfter)
	}
	h := s.history()
	if _, ok := h[strconv.Itoa(dr.stints[0].slot)]; !ok {
		t.Error("the history lost the first stint")
	}
	if got := h[strconv.Itoa(dr.stints[1].slot)]; len(got) < 2 {
		t.Error("the history has no laps in the second stint")
	}
}

func TestSessionsEndAndTheNextOneStarts(t *testing.T) {
	s := testSim(t, []string{"PRACTICE1", "RACE1"}, 300)
	runFor(s, 301)
	if s.phase != phaseSessionOver || s.name() != "PRACTICE1" {
		t.Fatalf("after the practice: %s phase %d, want PRACTICE1 over", s.name(), s.phase)
	}
	runFor(s, overPause)
	if s.name() != "RACE1" || s.phase != phaseGreen {
		t.Fatalf("after the pause: %s phase %d, want RACE1 green", s.name(), s.phase)
	}
	// the race ends once every car has crossed the line after the time
	runFor(s, 300)
	for limit := 0.0; s.phase != phaseSessionOver && limit < 2*95+1; limit += 0.25 {
		s.step(0.25)
	}
	if s.phase != phaseSessionOver || s.et > 300+2*95+1 {
		t.Fatalf("race phase %d at %.0f s, want over by %d s", s.phase, s.et, 300+2*95)
	}
	for i, d := range s.standings() {
		if d.FinishStatus != "FSTAT_FINISHED" {
			t.Errorf("%s did not finish", d.DriverName)
		}
		if i > 0 && d.LapsBehindLeader == 0 && d.TimeBehindLeader <= 0 {
			t.Errorf("P%d %s finished with no gap to the winner", d.Position, d.DriverName)
		}
	}
	runFor(s, overPause)
	if s.name() != "PRACTICE1" {
		t.Errorf("the sessions do not loop: %s", s.name())
	}
}

func TestPitStopsAreCountedAndStopTheCar(t *testing.T) {
	s := testSim(t, []string{"RACE1"}, 3600)
	sawStopped := false
	for t := 0.0; t < 14*95; t += 0.25 {
		s.step(0.25)
		for _, d := range s.standings() {
			if d.Pitting && d.CarVelocity.Velocity == 0 {
				sawStopped = true
			}
		}
	}
	stops := 0
	for _, d := range s.standings() {
		stops += d.Pitstops
	}
	if !sawStopped || stops == 0 {
		t.Errorf("no pit stops in 14 laps (stopped seen: %v, stops: %d)", sawStopped, stops)
	}
}

func TestRacesHaveARetirementALappedCarAndADisconnection(t *testing.T) {
	base := testSim(t, []string{"RACE1"}, 300)
	cfg := base.cfg
	cfg.Drivers = 12
	s := newSim(cfg, base.tr)
	if raceRole(10, 12) != roleRetires {
		t.Fatal("no roles with 12 drivers")
	}
	for limit := 0.0; s.phase != phaseSessionOver && limit < 600; limit += 0.25 {
		s.step(0.25)
	}
	if s.phase != phaseSessionOver {
		t.Fatal("the race did not end")
	}
	st := s.standings()
	byName := map[string]int{}
	for i, d := range st {
		byName[d.DriverName] = i
	}
	n := len(s.drivers)
	retired, lapped, gone := s.drivers[n-2], s.drivers[n-4], s.drivers[n-6]

	if i, ok := byName[retired.name]; !ok || st[i].FinishStatus != "FSTAT_DNF" || i != len(st)-1 {
		t.Errorf("the retired driver is not last with DNF: %+v", st[i])
	}
	if i := byName[lapped.name]; st[i].LapsBehindLeader < 1 || st[i].FinishStatus != "FSTAT_FINISHED" {
		t.Errorf("the repaired car is not a lap down: %.0f laps, %s", st[i].LapsBehindLeader, st[i].FinishStatus)
	}
	if _, ok := byName[gone.name]; ok {
		t.Error("the disconnected driver is still in the standings")
	}
}
