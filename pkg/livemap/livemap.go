package livemap

import (
	"bufio"
	"embed"
	"encoding/json"
	"errors"
	"image"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/layout"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/pubsub"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/resources"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/nicksnyder/go-i18n/v2/i18n"
)

//go:embed static
var staticFiles embed.FS

const (
	// flushInterval caps how often a frame is sent to the browsers. Updates
	// arriving in between are merged into the next frame.
	flushInterval = 100 * time.Millisecond

	writeWait  = 10 * time.Second
	pongWait   = 60 * time.Second
	pingPeriod = 25 * time.Second
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:    1024,
	WriteBufferSize:   16 * 1024,
	EnableCompression: true,
}

type LiveMap struct {
	serverId string
	path     string
	loc      *i18n.Localizer

	mu             sync.Mutex
	sessionRunning bool
	track          *frameTrack
	transform      *trackTransform
	sessionInfo    *model.SessionInfo
	standings      []model.StandingDriverData
	records        *records
	sectors        *sectorTracker
	dirty          bool
	clients        map[*client]struct{}

	standingsChan   <-chan model.LiveStandingData
	sessionInfoChan <-chan model.LiveSessionInfoData
}

func NewLiveMap(r *mux.Router, serverId, path string, loc *i18n.Localizer) *LiveMap {
	lm := &LiveMap{
		serverId:        serverId,
		path:            path,
		loc:             loc,
		clients:         map[*client]struct{}{},
		records:         newRecords(),
		sectors:         newSectorTracker(),
		standingsChan:   pubsub.LiveStandingDataPubSub.SubscribeLatest(pubsub.PubSubDriversSessionPreffix + serverId),
		sessionInfoChan: pubsub.LiveSessionInfoDataPubSub.SubscribeLatest(pubsub.PubSubSessionInfoPreffix + serverId),
	}

	go lm.run()

	if r != nil {
		lm.addHandlers(r)
	}
	return lm
}

func (lm *LiveMap) GetPath() string {
	return lm.path
}

// run merges the incoming updates and broadcasts at most one frame per
// flushInterval, and only when at least one browser is connected.
func (lm *LiveMap) run() {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case lsd := <-lm.standingsChan:
			lm.mu.Lock()
			lm.standings = lsd.Drivers
			lm.records.update(lsd.Drivers)
			lm.sectors.update(lsd.Drivers)
			lm.dirty = true
			lm.mu.Unlock()
		case lsi := <-lm.sessionInfoChan:
			si := lsi.SessionInfo
			lm.mu.Lock()
			lm.sessionInfo = &si
			lm.records.startSession(si.TrackName + "/" + si.Session)
			lm.sectors.forTrack(si.TrackName)
			lm.dirty = true
			lm.mu.Unlock()
		case <-ticker.C:
			lm.flush()
		}
	}
}

func (lm *LiveMap) flush() {
	lm.mu.Lock()
	if !lm.dirty || len(lm.clients) == 0 {
		lm.mu.Unlock()
		return
	}
	lm.dirty = false
	msg, err := lm.encodeLocked()
	clients := make([]*client, 0, len(lm.clients))
	for c := range lm.clients {
		clients = append(clients, c)
	}
	lm.mu.Unlock()

	if err != nil {
		log.Printf("livemap %s: encoding frame: %s", lm.serverId, err)
		return
	}
	for _, c := range clients {
		c.enqueue(msg)
	}
}

// encodeLocked builds the current frame. lm.mu must be held.
func (lm *LiveMap) encodeLocked() ([]byte, error) {
	// The session counts as running as soon as session data arrives, so the
	// timing tower works while the track map is still being downloaded.
	running := lm.sessionRunning || (lm.sessionInfo != nil && lm.sessionInfo.TrackName != "")
	f := buildFrame(running, lm.track, lm.sessionInfo, lm.standings, lm.transform)
	lm.records.apply(&f, lm.standings)
	if f.Running {
		f.SectorLines = lm.sectors.lines(lm.transform)
	}
	return json.Marshal(f)
}

func (lm *LiveMap) StartSession(ssd model.SelectedSessionData, svgTrackResource resources.Resource) {
	md, err := readSvgMetadata(svgTrackResource.FilePath())
	if err != nil {
		log.Printf("livemap %s: %s", lm.serverId, err)
	}

	lm.mu.Lock()
	defer lm.mu.Unlock()
	lm.sessionRunning = true
	lm.dirty = true
	if err != nil {
		// the timing tower still works without the map
		lm.track = nil
		lm.transform = nil
	} else {
		tr := newTrackTransform(md, layout.ScaleSVG)
		lm.transform = &tr
		lm.track = &frameTrack{
			URL:    "/resources/" + svgTrackResource.FileName(),
			Width:  md.Width,
			Height: md.Height,
		}
	}
	log.Printf("LiveMap endpoint started for Server %s (track %s)\n", lm.serverId, ssd.Track.Name)
}

func (lm *LiveMap) StopSession() {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	lm.sessionRunning = false
	lm.track = nil
	lm.transform = nil
	lm.standings = nil
	lm.sessionInfo = nil
	lm.records.reset()
	lm.sectors.reset()
	lm.dirty = true
}

// readSvgMetadata reads the JSON metadata that layout.BuildLayoutSVG appends
// to the SVG as a comment (the line before the closing "-->").
func readSvgMetadata(svgPath string) (layout.SvgMetadata, error) {
	var md layout.SvgMetadata
	f, err := os.Open(svgPath)
	if err != nil {
		return md, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	var lastLine, secondLastLine string
	for scanner.Scan() {
		secondLastLine = lastLine
		lastLine = scanner.Text()
	}
	if err := scanner.Err(); err != nil {
		return md, err
	}
	if strings.TrimSpace(secondLastLine) == "" {
		return md, errors.New("the svg file does not have the required metadata")
	}
	if err := json.Unmarshal([]byte(secondLastLine), &md); err != nil {
		return md, err
	}
	md.Rect = image.Rect(0, 0, int(md.Width), int(md.Height))
	return md, nil
}

// client is one browser connected to the livemap websocket.
type client struct {
	conn *websocket.Conn
	// send holds at most one pending frame: a slow browser skips frames
	// instead of slowing down the others.
	send chan []byte
}

func (c *client) enqueue(msg []byte) {
	for {
		select {
		case c.send <- msg:
			return
		default:
		}
		select {
		case <-c.send:
		default:
		}
	}
}

func (lm *LiveMap) register(c *client) {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	lm.clients[c] = struct{}{}
	// send the current state at once instead of waiting for the next update
	if msg, err := lm.encodeLocked(); err == nil {
		c.enqueue(msg)
	}
}

func (lm *LiveMap) unregister(c *client) {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	delete(lm.clients, c)
}

func (lm *LiveMap) websocketHandler(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Print("livemap upgrade:", err)
		return
	}
	c := &client{conn: conn, send: make(chan []byte, 1)}
	lm.register(c)
	defer lm.unregister(c)

	done := make(chan struct{})
	go c.readPump(done)
	c.writePump(done)
}

// readPump processes control frames (pong, close) and ignores any text the
// browser sends. It closes done when the connection is gone.
func (c *client) readPump(done chan<- struct{}) {
	defer close(done)
	c.conn.SetReadLimit(4096)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	for {
		if _, _, err := c.conn.ReadMessage(); err != nil {
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	}
}

func (c *client) writePump(done <-chan struct{}) {
	ping := time.NewTicker(pingPeriod)
	defer func() {
		ping.Stop()
		_ = c.conn.Close()
	}()
	for {
		select {
		case <-done:
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ping.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (lm *LiveMap) addHandlers(r *mux.Router) {
	static, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	index, err := fs.ReadFile(static, "index.html")
	if err != nil {
		panic(err)
	}
	r.HandleFunc("/livemap", lm.websocketHandler)
	r.HandleFunc("/live", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
	r.PathPrefix("/assets/").Handler(http.StripPrefix(lm.path+"/assets/", http.FileServer(http.FS(static))))
}
