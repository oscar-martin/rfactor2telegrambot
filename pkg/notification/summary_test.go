package notification

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"golang.org/x/text/language"
)

func spanish(t *testing.T) *i18n.Localizer {
	t.Helper()
	b := i18n.NewBundle(language.English)
	b.RegisterUnmarshalFunc("json", json.Unmarshal)
	if _, err := b.LoadMessageFile("../../active.es.json"); err != nil {
		t.Fatal(err)
	}
	return i18n.NewLocalizer(b, "es")
}

func TestRaceSummary(t *testing.T) {
	m := &Manager{loc: spanish(t)}
	results := []model.SessionResult{
		{Position: 1, DriverName: "Carlos Ortega", BestLapTime: 95.4, TopSpeed: 281.2},
		{Position: 2, DriverName: "Lucía <Navarro>", BestLapTime: 95.1, GapToLeader: 3.25, TopSpeed: 287.9},
		{Position: 3, DriverName: "Marcos Delgado", BestLapTime: 96, LapsBehind: 1},
	}
	for i := 4; i <= 12; i++ {
		results = append(results, model.SessionResult{Position: i, DriverName: "Piloto Extra", BestLapTime: 99})
	}
	subject, body := m.formatSummary(model.SessionSummary{ServerName: "F1Champs", SessionType: "RACE1", TrackName: "Imola", Results: results})

	if !strings.Contains(subject, "Sesión terminada") {
		t.Errorf("subject %q", subject)
	}
	for _, want := range []string{
		"Circuito: Imola",
		"<pre>",
		" 1 COR  01:35.400     Líder",
		" 2 L&lt;N  01:35.100    +3.250",
		" 3 MDE  01:36.000      +1 V",
		"12 PEX  01:39.000         -",
		"Vuelta rápida: <b>Lucía &lt;Navarro&gt;</b> 01:35.100",
		"Velocidad punta: <b>Lucía &lt;Navarro&gt;</b> 287.9 km/h",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the summary does not contain %q:\n%s", want, body)
		}
	}
	for _, emoji := range []string{"🏁", "⏱", "🚀"} {
		if strings.Contains(subject+body, emoji) {
			t.Errorf("the summary has the emoji %s", emoji)
		}
	}
	if strings.Contains(body, "<Navarro>") {
		t.Error("a driver name is not HTML escaped")
	}
}

func TestPracticeSummaryGapsAreToTheBestLap(t *testing.T) {
	m := &Manager{loc: spanish(t)}
	_, body := m.formatSummary(model.SessionSummary{SessionType: "PRACTICE1", TrackName: "Imola", Results: []model.SessionResult{
		{Position: 1, DriverName: "Carlos Ortega", BestLapTime: 95},
		{Position: 2, DriverName: "Elena Fuentes", BestLapTime: 95.75},
		{Position: 3, DriverName: "Sara Iglesias"},
	}})
	for _, want := range []string{" 2 EFU  01:35.750    +0.750", " 3 SIG          -         -"} {
		if !strings.Contains(body, want) {
			t.Errorf("the summary does not contain %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Velocidad punta") {
		t.Error("a top speed line without top speeds")
	}
}

func TestRetiredAndDisqualifiedDrivers(t *testing.T) {
	m := &Manager{loc: spanish(t)}
	_, body := m.formatSummary(model.SessionSummary{SessionType: "RACE1", Results: []model.SessionResult{
		{Position: 1, DriverName: "Carlos Ortega", BestLapTime: 95, FinishStatus: "FSTAT_FINISHED"},
		{Position: 2, DriverName: "Elena Fuentes", BestLapTime: 96, LapsBehind: 3, FinishStatus: "FSTAT_DNF"},
		{Position: 3, DriverName: "Sara Iglesias", BestLapTime: 97, GapToLeader: 4, FinishStatus: "FSTAT_DQ"},
	}})
	for _, want := range []string{" 2 EFU  01:36.000       DNF", " 3 SIG  01:37.000        DQ"} {
		if !strings.Contains(body, want) {
			t.Errorf("the summary does not contain %q:\n%s", want, body)
		}
	}
}
