// rf2sim simulates an rFactor 2 dedicated server for testing the bot without
// anybody driving: it serves the REST endpoints and the control panel
// websocket the bot uses, with cars going round a track, lap times, sectors,
// pit stops, a driver who leaves and rejoins, and sessions one after the
// other (practice, qualifying, race).
//
//	go run ./cmd/rf2sim
//	RF2_SERVERS="Simulador,http://127.0.0.1:5397" ./f1champshotlapbot
package main

import (
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/layout"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

//go:embed track.imola.json
var imola []byte

const tick = 250 * time.Millisecond

func main() {
	addr := flag.String("addr", "127.0.0.1:5397", "address to listen on")
	name := flag.String("name", "Simulador rF2", "server name reported to the bot")
	sessions := flag.String("sessions", "PRACTICE1,QUALIFY1,RACE1", "sessions to run in a loop, comma separated")
	length := flag.Duration("length", 8*time.Minute, "length of each session")
	baseLap := flag.Duration("lap", 95*time.Second, "lap time of the fastest driver")
	drivers := flag.Int("drivers", 12, "number of drivers (1-20)")
	trackFile := flag.String("track", "", "AIW track file in JSON (default: Imola)")
	trackName := flag.String("track-name", "", "track name (default: Imola, or the file name)")
	seed := flag.Int64("seed", time.Now().UnixNano(), "random seed")
	flag.Parse()

	raw, tname := imola, "Imola"
	if *trackFile != "" {
		b, err := os.ReadFile(*trackFile)
		if err != nil {
			log.Fatalf("reading the track: %s", err)
		}
		raw, tname = b, strings.TrimSuffix(strings.TrimPrefix(*trackFile, "track."), ".json")
	}
	if *trackName != "" {
		tname = *trackName
	}
	var aiw layout.AIW
	if err := json.Unmarshal(raw, &aiw); err != nil {
		log.Fatalf("parsing the track: %s", err)
	}
	tr, err := newTrack(aiw)
	if err != nil {
		log.Fatal(err)
	}

	cfg := config{
		ServerName: *name,
		TrackID:    "sim-" + strings.ToLower(strings.ReplaceAll(tname, " ", "-")),
		TrackName:  tname,
		Sessions:   strings.Split(*sessions, ","),
		Length:     length.Seconds(),
		BaseLap:    baseLap.Seconds(),
		Drivers:    *drivers,
		Seed:       *seed,
	}
	h := newHub()
	go run(newSim(cfg, tr), h)

	mux := http.NewServeMux()
	mux.HandleFunc("/rest/race/selection", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, model.SelectedSessionData{Track: model.Track{ID: cfg.TrackID, Name: cfg.TrackName, ShortName: cfg.TrackName}})
	})
	mux.HandleFunc("/rest/race/track/"+cfg.TrackID+"/trackmap", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("/rest/race/car/", carImage)
	mux.HandleFunc("/websocket/controlpanel", h.serve)

	log.Printf("rFactor 2 simulator %q on http://%s (%s, %s, %d drivers, sessions of %s)",
		cfg.ServerName, *addr, tname, *sessions, cfg.Drivers, *length)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

// run advances the simulation and broadcasts what rFactor 2 would send.
func run(s *sim, h *hub) {
	t := time.NewTicker(tick)
	defer t.Stop()
	lastSession, lastPhase := "", -1
	for n := 0; ; n++ {
		<-t.C
		s.step(tick.Seconds())
		if s.name() != lastSession || s.phase != lastPhase {
			log.Printf("session %s, phase %d", s.name(), s.phase)
			lastSession, lastPhase = s.name(), s.phase
		}
		h.broadcast("standings", s.standings())
		if n%4 == 0 {
			h.broadcast("sessionInfo", s.sessionInfo())
		}
		if n%8 == 0 {
			h.broadcast("standingsHistory", s.history())
		}
	}
}

// hub sends every message to all connected websocket clients; a slow
// client loses messages instead of slowing the others down.
type hub struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
}

func newHub() *hub { return &hub{clients: map[chan []byte]struct{}{}} }

func (h *hub) broadcast(kind string, body any) {
	b, err := json.Marshal(body)
	if err != nil {
		log.Printf("encoding %s: %s", kind, err)
		return
	}
	msg, _ := json.Marshal(map[string]any{"type": kind, "body": json.RawMessage(b)})
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		select {
		case c <- msg:
		default:
		}
	}
}

func (h *hub) serve(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	c := make(chan []byte, 32)
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
	}()
	log.Printf("client connected: %s", r.RemoteAddr)
	// read to notice when the client goes away
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case msg := <-c:
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-closed:
			log.Printf("client disconnected: %s", r.RemoteAddr)
			return
		}
	}
}

// carImage draws a small car picture in a colour taken from the car id.
func carImage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/rest/race/car/")
	id = strings.TrimSuffix(id, "/image")
	f := fnv.New32a()
	_, _ = f.Write([]byte(id))
	hsh := f.Sum32()
	body := color.RGBA{uint8(hsh), uint8(hsh >> 8), uint8(hsh >> 16), 255}
	img := image.NewRGBA(image.Rect(0, 0, 240, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 240; x++ {
			c := color.RGBA{24, 27, 34, 255}
			switch {
			case y > 40 && y < 90 && x > 20 && x < 220:
				c = body
			case y > 22 && y <= 40 && x > 80 && x < 170:
				c = color.RGBA{body.R / 2, body.G / 2, body.B / 2, 255}
			case (y-90)*(y-90)+(x-60)*(x-60) < 300, (y-90)*(y-90)+(x-180)*(x-180) < 300:
				c = color.RGBA{10, 10, 10, 255}
			}
			img.Set(x, y, c)
		}
	}
	w.Header().Set("Content-Type", "image/png")
	if err := png.Encode(w, img); err != nil {
		http.Error(w, fmt.Sprint(err), http.StatusInternalServerError)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
