package servers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/helper"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"

	"github.com/gorilla/websocket"
)

const (
	mtStandingHistory = "standingsHistory"
	mtStandings       = "standings"
	mtSessionInfo     = "sessionInfo"

	// dataTimeout is how long the server may stay silent before the session
	// is considered stopped (the socket stays open).
	dataTimeout = 5 * time.Second
	// readLimit protects against a broken peer sending a huge frame.
	readLimit = 16 << 20
)

type Message struct {
	MessageType string          `json:"type"`
	Body        json.RawMessage `json:"body,omitempty"`
}

// controlPanelURL builds the websocket URL of the rFactor2 control panel from
// the server's HTTP URL: https gives wss, anything else gives ws.
func controlPanelURL(serverURL string) (string, error) {
	raw := strings.TrimSpace(serverURL)
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid server url %q", serverURL)
	}
	scheme := "ws"
	if strings.EqualFold(u.Scheme, "https") || strings.EqualFold(u.Scheme, "wss") {
		scheme = "wss"
	}
	ws := url.URL{Scheme: scheme, Host: u.Host, Path: path.Join("/", u.Path, "/websocket/controlpanel")}
	return ws.String(), nil
}

// WebSocketReader connects to the rFactor2 server and processes its messages
// until the connection fails or ctx is cancelled. Only one reader runs per
// server: a call while another one is connecting or connected returns nil.
func (s *Server) WebSocketReader(ctx context.Context) error {
	if s.connecting == nil {
		return errors.New("server not created with NewServer")
	}
	if !s.connecting.CompareAndSwap(false, true) {
		return nil
	}
	defer s.connecting.Store(false)

	wsURL, err := controlPanelURL(s.URL)
	if err != nil {
		return err
	}

	dialer := &websocket.Dialer{
		Proxy:             http.ProxyFromEnvironment,
		HandshakeTimeout:  10 * time.Second,
		EnableCompression: true,
	}
	c, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", wsURL, err)
	}
	defer c.Close()
	c.SetReadLimit(readLimit)

	// unblock ReadJSON when the bot shuts down
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	s.WebSocketRunning = true
	log.Printf("connected to %s", wsURL)
	s.LiveSessionInfoDataChan <- s.fromMessageToLiveSessionInfoData(s.Name, s.ID, &model.SessionInfo{})

	messages := make(chan Message, 32)
	readErr := make(chan error, 1)
	go func() {
		defer close(messages)
		for {
			var m Message
			if err := c.ReadJSON(&m); err != nil {
				readErr <- err
				return
			}
			messages <- m
		}
	}()

	// dispatchMessages owns the session state; it returns when the reader
	// goroutine closes the channel.
	s.dispatchMessages(messages)

	s.WebSocketRunning = false
	s.reset()

	err = <-readErr
	if ctx.Err() != nil {
		return ctx.Err()
	}
	log.Printf("connection to %s closed: %s", wsURL, err)
	return err
}

func (s *Server) dispatchMessages(messages <-chan Message) {
	idle := time.NewTimer(dataTimeout)
	defer idle.Stop()

	for {
		select {
		case m, ok := <-messages:
			if !ok {
				return
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(dataTimeout)
			s.handleMessage(m)
		case <-idle.C:
			// publish the stopped state once, not on every timeout
			if s.ReceivingData {
				s.reset()
			}
			idle.Reset(dataTimeout)
		}
	}
}

func (s *Server) handleMessage(m Message) {
	if !s.ReceivingData {
		s.StartSessionPendingNotification = true
	}
	s.ReceivingData = true

	switch m.MessageType {
	case mtStandingHistory:
		shdd := map[string][]model.StandingHistoryDriverData{}
		if err := json.Unmarshal(m.Body, &shdd); err != nil {
			log.Printf("Error unmarshalling standingsHistory: %s\n", err.Error())
			return
		}
		s.LiveStandingHistoryChan <- s.fromMessageToLiveStandingHistoryData(s.Name, s.ID, &shdd)

	case mtStandings:
		sdd := []model.StandingDriverData{}
		if err := json.Unmarshal(m.Body, &sdd); err != nil {
			log.Printf("Error unmarshalling standings: %s\n", err.Error())
			return
		}
		if s.StartSessionPendingNotification &&
			s.SessionStarted.ServerID != "" &&
			len(sdd) > 0 /* player */ {
			s.StartSessionPendingNotification = false
			// only send the notification once at least one player comes in
			// otherwise, it's probably a session that was already running when the bot started
			log.Printf("Signaling First Driver entered in server %s. Session: %s\n", s.Name, s.SessionStarted.SessionType)
			s.FirstDriverEnteredChan <- s.SessionStarted
		}

		lsd, cp := s.fromMessageToLiveStandingData(s.Name, s.ID, sdd)
		s.lastStandings = lsd.Drivers
		if s.seenDrivers == nil {
			s.seenDrivers = map[string]model.StandingDriverData{}
		}
		for _, d := range lsd.Drivers {
			s.seenDrivers[d.DriverName] = d
		}
		s.LiveStandingChan <- lsd
		s.CarsPositionChan <- cp

	case mtSessionInfo:
		si := model.SessionInfo{}
		if err := json.Unmarshal(m.Body, &si); err != nil {
			log.Printf("Error unmarshalling sessionInfo: %s\n", err.Error())
			return
		}
		s.trackSessionChange(si)
		s.trackSessionEnd(si)
		s.LiveSessionInfoDataChan <- s.fromMessageToLiveSessionInfoData(s.Name, s.ID, &si)
	}
}

// trackSessionChange announces a new session when data starts to arrive and
// when the session type or the track changes on a running server (practice ->
// qualifying, or a new event). Per-driver stats are cleared on a change so
// best sectors and top speeds do not leak from one session into the next.
func (s *Server) trackSessionChange(si model.SessionInfo) {
	started := s.SessionStarted
	if started.ServerID != "" && started.SessionType == si.Session && started.TrackName == si.TrackName {
		return
	}
	if started.ServerID == "" {
		log.Printf("Server %s started receiving data for session: %s\n", s.Name, si.Session)
	} else {
		log.Printf("Server %s changed session: %s/%s -> %s/%s\n", s.Name, started.TrackName, started.SessionType, si.TrackName, si.Session)
		s.clearDriverStats()
	}
	s.lastStandings, s.sawRunning, s.summarySent = nil, false, false
	s.seenDrivers = map[string]model.StandingDriverData{}
	s.SessionStarted = model.ServerStarted{
		ServerName:  s.Name,
		ServerID:    s.ID,
		SessionType: si.Session,
		TrackName:   si.TrackName,
		EventTime:   si.CurrentEventTime,
	}
	s.ServerStartedChan <- s.SessionStarted
}

func (s *Server) fromMessageToLiveStandingHistoryData(serverName, serverID string, idToDriverDataSlice *map[string][]model.StandingHistoryDriverData) model.LiveStandingHistoryData {
	driversDataMap := map[string][]model.StandingHistoryDriverData{}
	// get driver names from map
	driverNames := []string{}

	// as drivers can come in and out of the server, we need to keep track of the total laps
	// by aggregating the laps of the drivers that have the same name
	// sort idToDriverDataSlice by key as their data is ordered by key id.
	sortedKeys := []string{}
	for k := range *idToDriverDataSlice {
		sortedKeys = append(sortedKeys, k)
	}
	// slot ids are numbers: "10" goes after "9"
	sort.Slice(sortedKeys, func(i, j int) bool {
		a, errA := strconv.Atoi(sortedKeys[i])
		b, errB := strconv.Atoi(sortedKeys[j])
		if errA != nil || errB != nil {
			return sortedKeys[i] < sortedKeys[j]
		}
		return a < b
	})

	playersPosition := map[string]int{}

	// iterate over map
	for _, k := range sortedKeys {
		driversData := (*idToDriverDataSlice)[k]
		if len(driversData) > 0 {
			driverName := driversData[0].DriverName
			existingDriversData, found := driversDataMap[driverName]
			if !found {
				driverNames = append(driverNames, driverName)
				driversDataMap[driverName] = driversData
			} else {
				numLaps := 0.0
				if len(existingDriversData) > 0.0 {
					numLaps = existingDriversData[len(existingDriversData)-1].TotalLaps
				}
				for i := range driversData {
					driversData[i].TotalLaps += numLaps
				}

				driversData = append(existingDriversData, driversData...)
				driversDataMap[driverName] = driversData
			}

			carId := s.DriverToCarId[driverName]

			topSpeedForDriver, topSpeedForDriverFound := s.TopSpeedForDriver[driverName]

			bestS1 := 0.0
			bestS2 := 0.0
			bestS3 := 0.0
			for i := range driversData {
				playerPosition, ok := playersPosition[driverName]
				if !ok {
					playerPosition = int(math.Inf(1))
				}
				if driversData[i].Position < playerPosition {
					playerPosition = driversData[i].Position
				}
				playersPosition[driverName] = playerPosition
				driversData[i].CarId = carId
				// the entry with TotalLaps n holds the time of lap n
				driversData[i].TopSpeed = -1.0
				if topSpeedForDriverFound {
					if kph, found := topSpeedForDriver[int(driversData[i].TotalLaps)]; found {
						driversData[i].TopSpeed = kph
					}
				}
				s1 := driversData[i].SectorTime1
				s2 := -1.0
				if s1 > 0.0 && driversData[i].SectorTime2 > 0.0 {
					s2 = driversData[i].SectorTime2 - s1
				}
				s3 := -1.0
				if s2 > 0.0 && driversData[i].LapTime > 0.0 {
					s3 = driversData[i].LapTime - s2 - s1
				}
				if bestS1 <= 0.0 {
					bestS1 = s1
				} else if s1 > 0.0 && s1 < bestS1 {
					bestS1 = s1
				}
				if bestS2 <= 0.0 {
					bestS2 = s2
				} else if s2 > 0.0 && s2 < bestS2 {
					bestS2 = s2
				}
				if bestS3 <= 0.0 {
					bestS3 = s3
				} else if s3 > 0.0 && s3 < bestS3 {
					bestS3 = s3
				}
			}

			s.BestSectorsForDriver[driverName] = Sectors{
				Sector1: bestS1,
				Sector2: bestS2,
				Sector3: bestS3,
			}
		}
	}

	// sort driver names by position
	sort.SliceStable(driverNames, func(i, j int) bool {
		pos1 := playersPosition[driverNames[i]]
		pos2 := playersPosition[driverNames[j]]
		bestLap1 := s.BestSectorsForDriver[driverNames[i]].TimeLap()
		bestLap2 := s.BestSectorsForDriver[driverNames[j]].TimeLap()
		if pos1 == pos2 {
			if bestLap1 > 0.0 && bestLap2 > 0.0 {
				return bestLap1 < bestLap2
			}
			return bestLap1 > 0.0
		}
		return pos1 < pos2
	})

	return model.LiveStandingHistoryData{
		ServerName:  serverName,
		ServerID:    serverID,
		DriverNames: driverNames,
		DriversData: driversDataMap,
	}
}

func (s *Server) fromMessageToLiveStandingData(serverName, serverID string, data []model.StandingDriverData) (model.LiveStandingData, []model.CarPosition) {
	carsPosition := []model.CarPosition{}
	sort.Slice(data, func(i, j int) bool {
		return data[i].Position < data[j].Position
	})

	for i := range data {
		// update car position
		{
			cp := data[i].CarPosition
			cp.DriverShortName = helper.GetDriverCodeName(data[i].DriverName)
			carsPosition = append(carsPosition, cp)
		}
		// lap in progress, numbered as in the standings history
		lap := s.currentLap(data[i])

		// update topSpeed
		{
			topSpeedPerLaps, found := s.TopSpeedForDriver[data[i].DriverName]
			if !found {
				s.TopSpeedForDriver[data[i].DriverName] = map[int]float64{}
				topSpeedPerLaps = s.TopSpeedForDriver[data[i].DriverName]
			}
			speed := data[i].CarVelocity.Velocity * 3.6
			if topSpeed, found := topSpeedPerLaps[lap]; !found || topSpeed < speed {
				topSpeedPerLaps[lap] = speed
			}
			// a copy: the map is still written here while the apps read it
			data[i].TopSpeedPerLap = maps.Clone(topSpeedPerLaps)
		}

		// update best sectors
		{
			bestSectors, found := s.BestSectorsForDriver[data[i].DriverName]
			if found {
				data[i].BestSectorTime1 = bestSectors.Sector1
				data[i].BestSectorTime2 = bestSectors.Sector2
				data[i].BestSectorTime3 = bestSectors.Sector3
			}
		}

		// update best lap
		{
			if data[i].BestLapTime == data[i].LastLapTime && data[i].BestLapTime > 0.0 {
				data[i].BestLap = lap - 1
				s.BestLapForDriver[data[i].DriverName] = lap - 1
			} else {
				bestLap, found := s.BestLapForDriver[data[i].DriverName]
				if !found {
					bestLap = -1
				}
				data[i].BestLap = bestLap
			}
		}

		// update driver car id
		{
			s.DriverToCarId[data[i].DriverName] = data[i].CarID
		}
	}

	slices.Reverse(carsPosition)
	return model.LiveStandingData{
		ServerName: serverName,
		ServerID:   serverID,
		Drivers:    data,
	}, carsPosition
}

func (s *Server) fromMessageToLiveSessionInfoData(serverName, serverID string, data *model.SessionInfo) model.LiveSessionInfoData {
	data.WebSocketRunning = s.WebSocketRunning
	data.ReceivingData = s.ReceivingData
	data.LiveMapPath = s.LiveMapPath
	data.LiveMapDomain = s.LiveMapDomain
	if data.ServerName == "-none-" {
		data.ServerName = serverID
	}

	return model.LiveSessionInfoData{
		ServerName:  serverName,
		ServerID:    serverID,
		SessionInfo: *data,
	}
}

// gamePhaseSessionOver is rFactor 2's game phase once the session has ended.
const gamePhaseSessionOver = 8

// trackSessionEnd sends the summary of a session once, when it goes over.
// A session the bot did not see running (it connected after the end) gets
// no summary.
func (s *Server) trackSessionEnd(si model.SessionInfo) {
	if si.GamePhase != gamePhaseSessionOver {
		s.sawRunning = true
		return
	}
	if !s.sawRunning || s.summarySent || len(s.lastStandings) == 0 || s.SessionEndedChan == nil {
		return
	}
	s.summarySent = true
	log.Printf("Session over in server %s: %s/%s\n", s.Name, si.TrackName, si.Session)
	s.SessionEndedChan <- buildSessionSummary(s.SessionStarted, s.lastStandings, s.seenDrivers)
}

// buildSessionSummary classifies the drivers of the last standings. Drivers
// seen earlier in the session but gone at the end (they disconnected) are
// added too: in a race at the bottom as DNF, otherwise by their best lap.
func buildSessionSummary(started model.ServerStarted, standings []model.StandingDriverData, seen map[string]model.StandingDriverData) model.SessionSummary {
	sum := model.SessionSummary{
		ServerName:  started.ServerName,
		ServerID:    started.ServerID,
		SessionType: started.SessionType,
		TrackName:   started.TrackName,
	}
	for _, d := range standings {
		r := model.SessionResult{
			Position:     d.Position,
			DriverName:   d.DriverName,
			Laps:         d.LapsCompleted,
			BestLapTime:  d.BestLapTime,
			GapToLeader:  d.TimeBehindLeader,
			LapsBehind:   d.LapsBehindLeader,
			Pitstops:     d.Pitstops,
			FinishStatus: d.FinishStatus,
		}
		for _, kmh := range d.TopSpeedPerLap {
			r.TopSpeed = math.Max(r.TopSpeed, kmh)
		}
		sum.Results = append(sum.Results, r)
	}
	sort.SliceStable(sum.Results, func(i, j int) bool { return sum.Results[i].Position < sum.Results[j].Position })

	present := map[string]bool{}
	for _, d := range standings {
		present[d.DriverName] = true
	}
	var gone []model.SessionResult
	for name, d := range seen {
		if present[name] {
			continue
		}
		r := model.SessionResult{
			DriverName:   name,
			Laps:         d.LapsCompleted,
			BestLapTime:  d.BestLapTime,
			Pitstops:     d.Pitstops,
			FinishStatus: d.FinishStatus,
		}
		for _, kmh := range d.TopSpeedPerLap {
			r.TopSpeed = math.Max(r.TopSpeed, kmh)
		}
		gone = append(gone, r)
	}
	if len(gone) == 0 {
		return sum
	}
	race := strings.HasPrefix(strings.ToUpper(started.SessionType), "RACE")
	if race {
		// most laps first
		sort.SliceStable(gone, func(i, j int) bool {
			if gone[i].Laps != gone[j].Laps {
				return gone[i].Laps > gone[j].Laps
			}
			return gone[i].DriverName < gone[j].DriverName
		})
		for i := range gone {
			if !strings.Contains(strings.ToUpper(gone[i].FinishStatus), "DQ") {
				gone[i].FinishStatus = "FSTAT_DNF"
			}
		}
		sum.Results = append(sum.Results, gone...)
	} else {
		sum.Results = append(sum.Results, gone...)
		sort.SliceStable(sum.Results, func(i, j int) bool {
			a, b := sum.Results[i].BestLapTime, sum.Results[j].BestLapTime
			if (a > 0) != (b > 0) {
				return a > 0
			}
			return a > 0 && a < b
		})
	}
	for i := range sum.Results {
		sum.Results[i].Position = i + 1
	}
	return sum
}
