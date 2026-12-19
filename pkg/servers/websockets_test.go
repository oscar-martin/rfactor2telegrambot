package servers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/resources"
)

func TestControlPanelURL(t *testing.T) {
	cases := map[string]string{
		"http://192.168.1.65:5397":     "ws://192.168.1.65:5397/websocket/controlpanel",
		"http://192.168.1.65:5397/":    "ws://192.168.1.65:5397/websocket/controlpanel",
		"https://live3.f1champs.es":    "wss://live3.f1champs.es/websocket/controlpanel",
		"HTTPS://live3.f1champs.es/":   "wss://live3.f1champs.es/websocket/controlpanel",
		"localhost:10001":              "ws://localhost:10001/websocket/controlpanel",
		"https://proxy.example/rf2/s1": "wss://proxy.example/rf2/s1/websocket/controlpanel",
	}
	for in, want := range cases {
		got, err := controlPanelURL(in)
		if err != nil {
			t.Errorf("controlPanelURL(%q) error: %s", in, err)
			continue
		}
		if got != want {
			t.Errorf("controlPanelURL(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := controlPanelURL("http://"); err == nil {
		t.Error("expected an error for an url without host")
	}
}

// testServer builds a Server whose output channels are collected by the test.
type collected struct {
	started   chan model.ServerStarted
	stopped   chan string
	standings chan model.LiveStandingData
	info      chan model.LiveSessionInfoData
}

func newTestServer(url string) (*Server, collected) {
	s := NewServer("S1", url, "")
	s.Name = "S1"
	s.LiveSessionInfoDataChan = make(chan model.LiveSessionInfoData)
	s.LiveStandingChan = make(chan model.LiveStandingData)
	s.LiveStandingHistoryChan = make(chan model.LiveStandingHistoryData)
	s.ThumbnailChan = make(chan resources.Resource)
	s.ServerStartedChan = make(chan model.ServerStarted)
	s.ServerStoppedChan = make(chan string)
	s.FirstDriverEnteredChan = make(chan model.ServerStarted)
	s.SelectedSessionDataChan = make(chan model.SelectedSessionData)
	s.CarsPositionChan = make(chan []model.CarPosition)

	c := collected{
		started:   make(chan model.ServerStarted, 100),
		stopped:   make(chan string, 100),
		standings: make(chan model.LiveStandingData, 1000),
		info:      make(chan model.LiveSessionInfoData, 1000),
	}
	go func() {
		for {
			select {
			case v := <-s.ServerStartedChan:
				c.started <- v
			case v := <-s.ServerStoppedChan:
				c.stopped <- v
			case v := <-s.LiveStandingChan:
				c.standings <- v
			case v := <-s.LiveSessionInfoDataChan:
				c.info <- v
			case <-s.LiveStandingHistoryChan:
			case <-s.FirstDriverEnteredChan:
			case <-s.CarsPositionChan:
			}
		}
	}()
	return &s, c
}

func send(t *testing.T, c *websocket.Conn, typ string, body any) {
	t.Helper()
	b, _ := json.Marshal(body)
	if err := c.WriteJSON(Message{MessageType: typ, Body: b}); err != nil {
		t.Fatalf("write: %s", err)
	}
}

func TestWebSocketReaderProcessesMessagesAndDetectsSessionChange(t *testing.T) {
	var connections atomic.Int32
	serverConn := make(chan *websocket.Conn, 1)
	rf2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/websocket/controlpanel" {
			http.NotFound(w, r)
			return
		}
		connections.Add(1)
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverConn <- c
	}))
	defer rf2.Close()

	s, out := newTestServer(rf2.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readerDone := make(chan error, 1)
	go func() { readerDone <- s.WebSocketReader(ctx) }()
	conn := <-serverConn

	// a second reader for the same server must not open another connection
	if err := s.WebSocketReader(ctx); err != nil {
		t.Fatalf("second reader: %s", err)
	}

	send(t, conn, mtSessionInfo, model.SessionInfo{TrackName: "Imola", Session: "PRACTICE1"})
	send(t, conn, mtSessionInfo, model.SessionInfo{TrackName: "Imola", Session: "PRACTICE1"})
	send(t, conn, mtStandings, []model.StandingDriverData{
		{SlotID: 1, DriverName: "Juan Pérez", Position: 1, CarVelocity: model.CarVelocity{Velocity: 50}},
	})
	send(t, conn, mtSessionInfo, model.SessionInfo{TrackName: "Imola", Session: "QUALIFY1"})

	first := waitFor(t, out.started)
	if first.SessionType != "PRACTICE1" {
		t.Fatalf("first session = %q", first.SessionType)
	}
	second := waitFor(t, out.started)
	if second.SessionType != "QUALIFY1" {
		t.Fatalf("second session = %q, want QUALIFY1", second.SessionType)
	}
	select {
	case extra := <-out.started:
		t.Fatalf("unexpected extra ServerStarted: %+v", extra)
	case <-time.After(100 * time.Millisecond):
	}

	lsd := waitFor(t, out.standings)
	if len(lsd.Drivers) != 1 || lsd.Drivers[0].DriverName != "Juan Pérez" {
		t.Fatalf("unexpected standings: %+v", lsd)
	}

	// closing the rF2 side ends the reader and publishes the stopped state
	_ = conn.Close()
	select {
	case <-readerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not return after the connection closed")
	}
	if id := waitFor(t, out.stopped); id != "S1" {
		t.Fatalf("stopped id = %q", id)
	}
	if n := connections.Load(); n != 1 {
		t.Fatalf("connections = %d, want 1", n)
	}
}

func TestWebSocketReaderStopsOnContextCancel(t *testing.T) {
	rf2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		// stay silent until the client goes away
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer rf2.Close()

	s, _ := newTestServer(rf2.URL)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.WebSocketReader(ctx) }()

	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not stop on context cancel")
	}
}

func waitFor[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for value")
	}
	var zero T
	return zero
}
