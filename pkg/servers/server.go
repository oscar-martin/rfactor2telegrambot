package servers

import (
	"fmt"
	"log"
	"sync"
	"sync/atomic"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/livemap"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/pubsub"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/resources"
)

const (
	serverCheckHttpPath          = "/"
	ServerStatusOffline          = "🔴"
	ServerStatusOnline           = "🟢"
	ServerStatusOnlineButNotData = "🟡"
	ServerPrefixCommand          = "Server"
)

type Sectors struct {
	Sector1 float64 `json:"sector1"`
	Sector2 float64 `json:"sector2"`
	Sector3 float64 `json:"sector3"`
}

func (s Sectors) TimeLap() float64 {
	if s.Sector1 > 0.0 && s.Sector2 > 0.0 && s.Sector3 > 0.0 {
		return s.Sector1 + s.Sector2 + s.Sector3
	}
	return -1.0
}

type Server struct {
	mu *sync.Mutex
	// connecting guards against two readers for the same server. It is a
	// pointer because Server values are copied around.
	connecting                      *atomic.Bool
	ID                              string `json:"id"`
	URL                             string `json:"url"`
	Name                            string
	WebSocketRunning                bool
	ReceivingData                   bool
	StartSessionPendingNotification bool
	BestSectorsForDriver            map[string]Sectors
	BestLapForDriver                map[string]int
	// TopSpeedForDriver holds, per driver, the top speed (km/h) of each lap,
	// keyed by the lap number counted from 1 across all the driver's stints.
	TopSpeedForDriver map[string]map[int]float64
	// driverStints tracks the stint (slot) of each driver, to number the
	// laps of a driver that left and rejoined the session.
	driverStints map[string]driverStint
	// end of session: the last standings, whether the session was seen
	// running and whether its summary went out already
	lastStandings []model.StandingDriverData
	sawRunning    bool
	summarySent   bool
	// seenDrivers is the last data of every driver seen in the session, so
	// drivers who disconnected still appear in the summary
	seenDrivers             map[string]model.StandingDriverData
	DriverToCarId           map[string]string
	SessionStarted          model.ServerStarted
	LiveSessionInfoDataChan chan model.LiveSessionInfoData     `json:"-"`
	LiveStandingHistoryChan chan model.LiveStandingHistoryData `json:"-"`
	LiveStandingChan        chan model.LiveStandingData        `json:"-"`
	ThumbnailChan           chan resources.Resource            `json:"-"`
	ServerStartedChan       chan model.ServerStarted           `json:"-"`
	ServerStoppedChan       chan string                        `json:"-"`
	FirstDriverEnteredChan  chan model.ServerStarted           `json:"-"`
	SessionEndedChan        chan model.SessionSummary          `json:"-"`
	SelectedSessionDataChan chan model.SelectedSessionData     `json:"-"`
	CarsPositionChan        chan []model.CarPosition           `json:"-"`
	cancelDownloadingChan   chan bool                          `json:"-"`
	LiveMap                 *livemap.LiveMap                   `json:"-"`
	LiveMapPath             string                             `json:"liveMapPath"`
	LiveMapDomain           string                             `json:"liveMapDomain"`
}

func NewServer(id, url, domain string) Server {
	return Server{
		mu:                   &sync.Mutex{},
		connecting:           &atomic.Bool{},
		ID:                   id,
		URL:                  url,
		LiveMapDomain:        domain,
		WebSocketRunning:     false,
		ReceivingData:        false,
		BestSectorsForDriver: make(map[string]Sectors),
		DriverToCarId:        make(map[string]string),
		BestLapForDriver:     make(map[string]int),
		TopSpeedForDriver:    make(map[string]map[int]float64),
	}
}

func (s *Server) eventHandler() {
	startedChan := pubsub.SessionStartedPubSub.Subscribe(pubsub.PubSubSessionStartedPreffix)
	stoppedChan := pubsub.SessionStoppedPubSub.Subscribe(pubsub.PubSubSessionStoppedPreffix)
	selectedSessionData := pubsub.SelectedSessionDataPubSub.Subscribe(pubsub.PubSubSelectedSessionDataPreffix + s.ID)
	for {
		select {
		case ss := <-startedChan:
			if ss.ServerID == s.ID {
				// SessionStarted is owned by the websocket reader goroutine
				if s.cancelDownloadingChan != nil {
					close(s.cancelDownloadingChan)
				}
				s.cancelDownloadingChan = make(chan bool)
				// fetch session data and send it to the channel
				go retryWithCancel(func() error {
					ssd, err := getSelectedSessionData(s.URL)
					if err != nil {
						log.Printf("Error getting selected session data: %s. It will be retried soon\n", err)
						return err
					}
					log.Printf("Selected session data received for Server %s\n", s.ID)
					s.SelectedSessionDataChan <- ssd
					return nil
				}, s.cancelDownloadingChan)
			}
		case id := <-stoppedChan:
			if id == s.ID {
				// force to stop any pending download (due to errors)
				if s.cancelDownloadingChan != nil {
					close(s.cancelDownloadingChan)
					s.cancelDownloadingChan = nil
				}
				s.LiveMap.StopSession()
			}
		case ssd := <-selectedSessionData:
			s.cancelDownloadingChan = make(chan bool)
			// fetch track thumbnail and send it to the channel
			go retryWithCancel(func() error {
				t, err := buildTrackThumbnail(s.URL, ssd)
				if err != nil {
					log.Printf("Error getting track thumbnail data: %s. It will be retried soon\n", err)
					return err
				}
				log.Printf("Track thumbnail received for Server %s\n", s.ID)
				s.ThumbnailChan <- t
				return nil
			}, s.cancelDownloadingChan)

			// fetch track svg
			go retryWithCancel(func() error {
				svgTrackResource, err := buildTrackSvg(s.URL, ssd)
				if err != nil {
					log.Printf("Error getting track svg data: %s. It will be retried soon\n", err)
					return err
				}
				log.Printf("SVG Track received for Server %s\n", s.ID)
				s.LiveMap.StartSession(ssd, svgTrackResource)
				return nil
			}, s.cancelDownloadingChan)
		}
	}
}

func (s Server) Status() string {
	status := ServerStatusOffline
	if s.WebSocketRunning {
		if s.ReceivingData {
			status = ServerStatusOnline
		} else {
			status = ServerStatusOnlineButNotData
		}
	}
	return status
}

func (s Server) StatusAndName() string {
	return fmt.Sprintf("%s %s", s.Status(), s.Name)
}

// clearDriverStats forgets the per-driver stats of the current session.
func (s *Server) clearDriverStats() {
	s.BestSectorsForDriver = make(map[string]Sectors)
	s.DriverToCarId = make(map[string]string)
	s.BestLapForDriver = make(map[string]int)
	s.TopSpeedForDriver = make(map[string]map[int]float64)
	s.driverStints = make(map[string]driverStint)
}

// reset publishes the "no session" state. It must run on the goroutine that
// owns the session state (the websocket reader), and it does not hold any
// lock while it sends on the channels.
func (s *Server) reset() {
	s.ReceivingData = false
	s.StartSessionPendingNotification = false
	s.clearDriverStats()
	s.SessionStarted = model.ServerStarted{}
	{
		body := map[string][]model.StandingHistoryDriverData{}
		s.LiveStandingHistoryChan <- s.fromMessageToLiveStandingHistoryData(s.Name, s.ID, &body)
	}
	{
		body := []model.StandingDriverData{}
		lsd, cp := s.fromMessageToLiveStandingData(s.Name, s.ID, body)
		s.LiveStandingChan <- lsd
		s.CarsPositionChan <- cp
	}
	{
		body := model.SessionInfo{}
		s.LiveSessionInfoDataChan <- s.fromMessageToLiveSessionInfoData(s.Name, s.ID, &body)
	}
	{
		s.ServerStoppedChan <- s.ID
	}
}

// driverStint is the slot a driver drives in, the laps completed before it
// and the laps completed in it.
type driverStint struct {
	slotID     int
	lapsBefore int
	laps       int
}

// currentLap returns the number of the lap the driver is driving, counted
// from 1 across all the driver's stints, as the standings history does.
// A new slot, or a lap count that goes back, starts a new stint.
func (s *Server) currentLap(d model.StandingDriverData) int {
	if s.driverStints == nil {
		s.driverStints = make(map[string]driverStint)
	}
	st, found := s.driverStints[d.DriverName]
	if !found {
		st = driverStint{slotID: d.SlotID}
	} else if st.slotID != d.SlotID || d.LapsCompleted < st.laps {
		// the lap left unfinished does not count: the new stint's first lap
		// takes its number, as in the standings history
		lapsBefore := st.lapsBefore + st.laps
		delete(s.TopSpeedForDriver[d.DriverName], lapsBefore+1)
		st = driverStint{slotID: d.SlotID, lapsBefore: lapsBefore}
	}
	st.laps = d.LapsCompleted
	s.driverStints[d.DriverName] = st
	return st.lapsBefore + d.LapsCompleted + 1
}
