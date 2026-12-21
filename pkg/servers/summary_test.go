package servers

import (
	"strings"
	"testing"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

func summaryServer() (*Server, chan model.SessionSummary) {
	s := NewServer("S1", "http://x", "")
	s.Name = "S1"
	ch := make(chan model.SessionSummary, 4)
	s.SessionEndedChan = ch
	s.ServerStartedChan = make(chan model.ServerStarted, 4)
	return &s, ch
}

func info(session string, phase int) model.SessionInfo {
	return model.SessionInfo{TrackName: "Imola", Session: session, GamePhase: phase}
}

func (s *Server) sessionInfoMsg(si model.SessionInfo) {
	s.trackSessionChange(si)
	s.trackSessionEnd(si)
}

func TestSummaryIsSentOnceWhenTheSessionEnds(t *testing.T) {
	s, ch := summaryServer()
	s.sessionInfoMsg(info("RACE1", 5))
	s.lastStandings = []model.StandingDriverData{
		{DriverName: "B", Position: 2, BestLapTime: 96, TimeBehindLeader: 3.5, TopSpeedPerLap: map[int]float64{1: 280, 2: 285}},
		{DriverName: "A", Position: 1, BestLapTime: 95, LapsCompleted: 20},
	}
	s.sessionInfoMsg(info("RACE1", 8))
	s.sessionInfoMsg(info("RACE1", 8))

	if len(ch) != 1 {
		t.Fatalf("%d summaries sent, want 1", len(ch))
	}
	sum := <-ch
	if sum.SessionType != "RACE1" || sum.TrackName != "Imola" || sum.ServerID != "S1" {
		t.Errorf("summary header %+v", sum)
	}
	if len(sum.Results) != 2 || sum.Results[0].DriverName != "A" || sum.Results[1].TopSpeed != 285 {
		t.Errorf("results %+v", sum.Results)
	}

	// the next session gets its own summary
	s.sessionInfoMsg(info("PRACTICE2", 5))
	s.lastStandings = []model.StandingDriverData{{DriverName: "A", Position: 1}}
	s.sessionInfoMsg(info("PRACTICE2", 8))
	if len(ch) != 1 {
		t.Fatalf("the next session sent %d summaries, want 1", len(ch))
	}
}

func TestNoSummaryForASessionNotSeenRunning(t *testing.T) {
	s, ch := summaryServer()
	// the bot connects when the session is already over
	s.lastStandings = []model.StandingDriverData{{DriverName: "A", Position: 1}}
	s.sessionInfoMsg(info("RACE1", 8))
	if len(ch) != 0 {
		t.Error("a summary was sent for a session the bot did not see")
	}
}

func TestDriversWhoDisconnectedAreInTheSummary(t *testing.T) {
	started := model.ServerStarted{ServerID: "S1", SessionType: "RACE1", TrackName: "Imola"}
	final := []model.StandingDriverData{
		{DriverName: "A", Position: 1, LapsCompleted: 20, FinishStatus: "FSTAT_FINISHED"},
		{DriverName: "B", Position: 2, LapsCompleted: 20, FinishStatus: "FSTAT_FINISHED"},
		{DriverName: "C", Position: 3, LapsCompleted: 12, FinishStatus: "FSTAT_DNF"},
	}
	seen := map[string]model.StandingDriverData{
		"A": final[0], "B": final[1], "C": final[2],
		"D": {DriverName: "D", LapsCompleted: 5, BestLapTime: 96, TopSpeedPerLap: map[int]float64{3: 290}},
		"E": {DriverName: "E", LapsCompleted: 15, FinishStatus: "FSTAT_NONE"},
	}
	sum := buildSessionSummary(started, final, seen)
	got := []string{}
	for _, r := range sum.Results {
		got = append(got, r.DriverName+":"+r.FinishStatus)
	}
	want := []string{"A:FSTAT_FINISHED", "B:FSTAT_FINISHED", "C:FSTAT_DNF", "E:FSTAT_DNF", "D:FSTAT_DNF"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("race classification %v, want %v", got, want)
	}
	if sum.Results[4].Position != 5 || sum.Results[4].TopSpeed != 290 {
		t.Errorf("disconnected driver %+v", sum.Results[4])
	}
}

func TestDisconnectedDriversInPracticeKeepTheirLap(t *testing.T) {
	started := model.ServerStarted{SessionType: "PRACTICE1"}
	final := []model.StandingDriverData{
		{DriverName: "A", Position: 1, BestLapTime: 95},
		{DriverName: "B", Position: 2, BestLapTime: 97},
		{DriverName: "C", Position: 3},
	}
	seen := map[string]model.StandingDriverData{
		"A": final[0], "B": final[1], "C": final[2],
		"D": {DriverName: "D", BestLapTime: 96},
	}
	sum := buildSessionSummary(started, final, seen)
	got := []string{}
	for _, r := range sum.Results {
		got = append(got, r.DriverName)
	}
	if strings.Join(got, "") != "ADBC" {
		t.Errorf("practice classification %v, want A D B C", got)
	}
	for i, r := range sum.Results {
		if r.Position != i+1 || strings.Contains(r.FinishStatus, "DNF") {
			t.Errorf("practice result %+v", r)
		}
	}
}
