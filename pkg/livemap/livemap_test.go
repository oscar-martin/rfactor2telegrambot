package livemap

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/pubsub"
)

func newTestLiveMap(t *testing.T, serverID string) (*LiveMap, *httptest.Server) {
	t.Helper()
	root := mux.NewRouter()
	sub := root.PathPrefix("/servers/0").Subrouter()
	lm := NewLiveMap(sub, serverID, "/servers/0", nil)
	ts := httptest.NewServer(root)
	t.Cleanup(ts.Close)
	return lm, ts
}

func dial(t *testing.T, ts *httptest.Server) *websocket.Conn {
	t.Helper()
	u := "ws" + strings.TrimPrefix(ts.URL, "http") + "/servers/0/livemap"
	c, _, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		t.Fatalf("dial: %s", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func readFrameUntil(t *testing.T, c *websocket.Conn, cond func(frame) bool) frame {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	_ = c.SetReadDeadline(deadline)
	for time.Now().Before(deadline) {
		var f frame
		if err := c.ReadJSON(&f); err != nil {
			t.Fatalf("read: %s", err)
		}
		if cond(f) {
			return f
		}
	}
	t.Fatal("condition not met before the deadline")
	return frame{}
}

func TestLiveMapStreamsStandingsWithoutStartRequest(t *testing.T) {
	const id = "test-stream"
	_, ts := newTestLiveMap(t, id)
	c := dial(t, ts)

	// the current (empty) state arrives at once, no "start" message needed
	f := readFrameUntil(t, c, func(frame) bool { return true })
	if f.Running {
		t.Fatalf("expected no running session, got %+v", f)
	}

	pubsub.LiveSessionInfoDataPubSub.Publish(pubsub.PubSubSessionInfoPreffix+id, model.LiveSessionInfoData{
		ServerID:    id,
		SessionInfo: model.SessionInfo{TrackName: "Imola", Session: "RACE1", EndEventTime: 3600, CurrentEventTime: 60},
	})
	pubsub.LiveStandingDataPubSub.Publish(pubsub.PubSubDriversSessionPreffix+id, model.LiveStandingData{
		ServerID: id,
		Drivers: []model.StandingDriverData{
			{SlotID: 7, DriverName: "Juan Pedraza", Position: 2},
			{SlotID: 3, DriverName: "Juan Pérez", Position: 1, BestLapTime: 90.5},
		},
	})

	f = readFrameUntil(t, c, func(f frame) bool { return f.Running && len(f.Cars) == 2 })
	if f.Session == nil || f.Session.TrackName != "Imola" {
		t.Fatalf("missing session: %+v", f.Session)
	}
	if f.Cars[0].ID != 3 || f.Cars[0].Position != 1 || f.Cars[1].ID != 7 {
		t.Fatalf("cars not sorted by position or wrong ids: %+v", f.Cars)
	}
	// "Juan Pérez" and "Juan Pedraza" share the code JPE: the browser keys
	// cars by slot id, so they no longer collide on the map
	if f.Cars[0].Code != "JPÉ" || f.Cars[1].Code != "JPE" {
		t.Fatalf("codes = %q %q", f.Cars[0].Code, f.Cars[1].Code)
	}
	if f.Cars[0].OnMap {
		t.Fatal("cars must not be placed on the map before the track is known")
	}
}

func TestLiveMapPlacesCarsOnTrackAfterStartSession(t *testing.T) {
	const id = "test-track"
	lm, ts := newTestLiveMap(t, id)

	dir := t.TempDir()
	svg := filepath.Join(dir, "track_x.svg")
	content := "<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>\n<!--\n" +
		`{"minX":90,"maxX":738,"offsetX":109.2,"minZ":90,"maxZ":1448,"offsetZ":829.7,"rotate":true,"width":1448,"height":738}` +
		"\n-->"
	if err := os.WriteFile(svg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	md, err := readSvgMetadata(svg)
	if err != nil {
		t.Fatalf("readSvgMetadata: %s", err)
	}
	if md.Width != 1448 || !md.Rotate || md.Rect.Max.Y != 738 {
		t.Fatalf("unexpected metadata %+v", md)
	}

	tr := newTrackTransform(md, 0.75)
	lm.mu.Lock()
	lm.sessionRunning = true
	lm.transform = &tr
	lm.track = &frameTrack{URL: "/resources/track_x.svg", Width: md.Width, Height: md.Height}
	lm.mu.Unlock()

	c := dial(t, ts)
	pubsub.LiveStandingDataPubSub.Publish(pubsub.PubSubDriversSessionPreffix+id, model.LiveStandingData{
		Drivers: []model.StandingDriverData{{SlotID: 1, DriverName: "A B", Position: 1, CarPosition: model.CarPosition{X: 100, Z: 200}}},
	})
	f := readFrameUntil(t, c, func(f frame) bool { return len(f.Cars) == 1 })
	wantX, wantY := tr.apply(100, 200)
	if !f.Cars[0].OnMap || f.Cars[0].X != round2(wantX) || f.Cars[0].Y != round2(wantY) {
		t.Fatalf("car = %+v, want on map at (%.2f, %.2f)", f.Cars[0], wantX, wantY)
	}
	if f.Track == nil || f.Track.URL != "/resources/track_x.svg" {
		t.Fatalf("track = %+v", f.Track)
	}

	lm.StopSession()
	pubsub.LiveSessionInfoDataPubSub.Publish(pubsub.PubSubSessionInfoPreffix+id, model.LiveSessionInfoData{})
	readFrameUntil(t, c, func(f frame) bool { return !f.Running && len(f.Cars) == 0 && f.Track == nil })
}

func TestLiveMapServesPageAndAssets(t *testing.T) {
	_, ts := newTestLiveMap(t, "test-page")
	for path, want := range map[string]string{
		"/servers/0/live":             "assets/app.js",
		"/servers/0/assets/app.js":    "new WebSocket",
		"/servers/0/assets/style.css": ".tower",
	} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Errorf("GET %s: status %d, body does not contain %q", path, res.StatusCode, want)
		}
	}
}

func TestSlowClientDoesNotBlockBroadcast(t *testing.T) {
	c := &client{send: make(chan []byte, 1)}
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			b, _ := json.Marshal(i)
			c.enqueue(b)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("enqueue blocked on a client that does not read")
	}
	if got := string(<-c.send); got != "999" {
		t.Fatalf("pending frame = %s, want the latest (999)", got)
	}
}
