package notification

import (
	"fmt"
	"html"
	"strings"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/helper"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

func (m *Manager) text(id, other string) string {
	return m.loc.MustLocalize(&i18n.LocalizeConfig{DefaultMessage: &i18n.Message{ID: id, Other: other}})
}

// formatSummary is the Telegram message (HTML) for a session that ended:
// the whole classification, the fastest lap and the top speed.
func (m *Manager) formatSummary(sum model.SessionSummary) (string, string) {
	subject := m.text("notification.sessionEnded", "Session over:")
	var b strings.Builder
	b.WriteString(html.EscapeString(model.ServerStarted{
		ServerName: sum.ServerName, SessionType: sum.SessionType, TrackName: sum.TrackName,
	}.String()))
	b.WriteString("\n")

	results := make([]model.SessionResult, 0, len(sum.Results))
	for _, r := range sum.Results {
		if r.Position > 0 {
			results = append(results, r)
		}
	}
	if len(results) == 0 {
		return subject, b.String()
	}

	race := isRace(strings.ToLower(sum.SessionType))
	leaderBest := results[0].BestLapTime
	rows := results
	b.WriteString("<pre>")
	fmt.Fprintf(&b, "%2s %-4s %9s %9s\n", "P",
		m.text("apps.headerDriver", "DRI"), m.text("apps.headerBest", "Best"), m.text("notification.headerGap", "Gap"))
	for i, r := range rows {
		gap := ""
		switch {
		case i == 0:
			gap = m.text("notification.leader", "Leader")
		case race && r.LapsBehind >= 1:
			gap = fmt.Sprintf(m.text("notification.lapsBehind", "+%d L"), int(r.LapsBehind))
		case race && r.GapToLeader > 0:
			gap = fmt.Sprintf("+%.3f", r.GapToLeader)
		case !race && r.BestLapTime > 0 && leaderBest > 0:
			gap = fmt.Sprintf("+%.3f", r.BestLapTime-leaderBest)
		default:
			gap = "-"
		}
		switch status := strings.ToUpper(r.FinishStatus); {
		case strings.Contains(status, "DQ"):
			gap = "DQ"
		case strings.Contains(status, "DNF"):
			gap = "DNF"
		}
		// pad before escaping, so "&" in a name does not shift the columns
		fmt.Fprintf(&b, "%2d %s %9s %9s\n", r.Position, html.EscapeString(fmt.Sprintf("%-4s", helper.GetDriverCodeName(r.DriverName))),
			bestLap(r.BestLapTime), gap)
	}
	b.WriteString("</pre>\n")

	fastest, top := -1, -1
	for i, r := range results {
		if r.BestLapTime > 0 && (fastest < 0 || r.BestLapTime < results[fastest].BestLapTime) {
			fastest = i
		}
		if r.TopSpeed > 0 && (top < 0 || r.TopSpeed > results[top].TopSpeed) {
			top = i
		}
	}
	if fastest >= 0 {
		fmt.Fprintf(&b, "%s: <b>%s</b> %s\n", m.text("notification.fastestLap", "Fastest lap"),
			html.EscapeString(results[fastest].DriverName), helper.SecondsToMinutes(results[fastest].BestLapTime))
	}
	if top >= 0 {
		fmt.Fprintf(&b, "%s: <b>%s</b> %.1f km/h\n", m.text("notification.topSpeed", "Top speed"),
			html.EscapeString(results[top].DriverName), results[top].TopSpeed)
	}
	return subject, strings.TrimRight(b.String(), "\n")
}

func bestLap(t float64) string {
	if t <= 0 {
		return "-"
	}
	return helper.SecondsToMinutes(t)
}
