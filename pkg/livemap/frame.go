package livemap

import (
	"math"
	"sort"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/helper"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

// frame is the message sent to the browser. It carries the whole state, so a
// client that misses frames (or reconnects) never ends up out of sync.
type frame struct {
	Type    string        `json:"type"`
	Running bool          `json:"running"`
	Track   *frameTrack   `json:"track"`
	Session *frameSession `json:"session"`
	Cars    []frameCar    `json:"cars"`
	Bests   *frameBests   `json:"bests,omitempty"`
	// where each sector starts, learnt from the cars
	SectorLines []frameSectorLine `json:"sectorLines,omitempty"`
}

type frameTrack struct {
	URL    string  `json:"url"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type frameSession struct {
	ServerName  string   `json:"serverName"`
	TrackName   string   `json:"trackName"`
	Session     string   `json:"session"`
	CurrentET   float64  `json:"et"`
	EndET       float64  `json:"endEt"`
	MaxLaps     int      `json:"maxLaps"`
	LapDistance float64  `json:"lapDistance"`
	GamePhase   int      `json:"gamePhase"`
	YellowFlag  string   `json:"yellowFlag"`
	SectorFlags []string `json:"sectorFlags"`
	AmbientTemp float64  `json:"ambientTemp"`
	TrackTemp   float64  `json:"trackTemp"`
	Raining     float64  `json:"raining"`
}

type frameCar struct {
	ID           int     `json:"id"`
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	Number       string  `json:"num,omitempty"`
	Team         string  `json:"team,omitempty"`
	Vehicle      string  `json:"vehicle,omitempty"`
	Class        string  `json:"cls,omitempty"`
	Position     int     `json:"pos"`
	X            float64 `json:"x"`
	Y            float64 `json:"y"`
	OnMap        bool    `json:"onMap"`
	Laps         int     `json:"laps"`
	LapDistance  float64 `json:"lapDist"`
	Sector       string  `json:"sector,omitempty"`
	GapLeader    float64 `json:"gap"`
	LapsLeader   float64 `json:"lapsGap"`
	GapNext      float64 `json:"int"`
	LapsNext     float64 `json:"lapsInt"`
	LastLap      float64 `json:"last"`
	BestLap      float64 `json:"best"`
	CurrentS1    float64 `json:"curS1"`
	CurrentS2    float64 `json:"curS2"`
	SpeedKmh     float64 `json:"kmh"`
	Pitting      bool    `json:"pit"`
	InGarage     bool    `json:"garage"`
	Pitstops     int     `json:"stops"`
	Penalties    int     `json:"pen"`
	FinishStatus string  `json:"fin,omitempty"`
	Flag         string  `json:"flag,omitempty"`
	// filled in by records: individual sector times (0 = unknown)
	LastSectors [3]float64 `json:"ls"`
	BestSectors [3]float64 `json:"bs"`
	TopSpeed    float64    `json:"top"`
}

// buildFrame turns the latest standings and session info into a frame.
// transform is nil while the track map is not available: cars are then sent
// for the timing tower but without a position on the map.
func buildFrame(running bool, track *frameTrack, si *model.SessionInfo, standings []model.StandingDriverData, transform *trackTransform) frame {
	f := frame{Type: "state", Running: running, Cars: []frameCar{}}
	if !running {
		return f
	}
	f.Track = track
	if si != nil && si.TrackName != "" {
		f.Session = &frameSession{
			ServerName:  si.ServerName,
			TrackName:   si.TrackName,
			Session:     si.Session,
			CurrentET:   si.CurrentEventTime,
			EndET:       si.EndEventTime,
			MaxLaps:     si.MaximumLaps,
			LapDistance: si.LapDistance,
			GamePhase:   si.GamePhase,
			YellowFlag:  si.YellowFlagState,
			SectorFlags: si.SectorFlag,
			AmbientTemp: si.AmbientTemp,
			TrackTemp:   si.TrackTemp,
			Raining:     si.Raining,
		}
	}

	for _, d := range standings {
		c := frameCar{
			ID:           d.SlotID,
			Code:         helper.GetDriverCodeName(d.DriverName),
			Name:         d.DriverName,
			Number:       d.CarNumber,
			Team:         d.FullTeamName,
			Vehicle:      d.VehicleName,
			Class:        d.CarClass,
			Position:     d.Position,
			Laps:         d.LapsCompleted,
			LapDistance:  d.LapDistance,
			Sector:       d.Sector,
			GapLeader:    d.TimeBehindLeader,
			LapsLeader:   d.LapsBehindLeader,
			GapNext:      d.TimeBehindNext,
			LapsNext:     d.LapsBehindNext,
			LastLap:      d.LastLapTime,
			BestLap:      d.BestLapTime,
			CurrentS1:    d.CurrentSectorTime1,
			CurrentS2:    d.CurrentSectorTime2,
			SpeedKmh:     math.Round(d.CarVelocity.Velocity * 3.6),
			Pitting:      d.Pitting,
			InGarage:     d.InGarageStall,
			Pitstops:     d.Pitstops,
			Penalties:    d.Penalties,
			FinishStatus: d.FinishStatus,
			Flag:         d.Flag,
		}
		if transform != nil {
			c.X, c.Y = transform.apply(d.CarPosition.X, d.CarPosition.Z)
			c.X = round2(c.X)
			c.Y = round2(c.Y)
			c.OnMap = true
		}
		f.Cars = append(f.Cars, c)
	}
	sort.SliceStable(f.Cars, func(i, j int) bool {
		return f.Cars[i].Position < f.Cars[j].Position
	})
	return f
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
