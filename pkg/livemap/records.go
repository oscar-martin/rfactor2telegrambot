package livemap

import (
	"math"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

// records keeps, for the current session, each driver's best sectors and top
// speed, so the timing tower can colour personal bests (green) and session
// bests (purple). rFactor 2 only sends the sectors of the last lap.
type records struct {
	session string
	drivers map[string]*driverRecords
}

type driverRecords struct {
	sectors [3]float64 // best individual sector times, 0 when unknown
	top     float64    // km/h
}

// frameBests are the session bests, sent once per frame.
type frameBests struct {
	Sectors [3]float64 `json:"s"`
	Top     float64    `json:"top"`
}

func newRecords() *records { return &records{drivers: map[string]*driverRecords{}} }

// startSession forgets the records when the session changes.
func (r *records) startSession(name string) {
	if name != r.session {
		r.session = name
		r.drivers = map[string]*driverRecords{}
	}
}

func (r *records) reset() { r.session, r.drivers = "", map[string]*driverRecords{} }

// lastSectors are the individual sector times of the last lap; rFactor 2
// sends them cumulative. 0 means unknown.
func lastSectors(d model.StandingDriverData) [3]float64 {
	var s [3]float64
	if d.LastSectorTime1 > 0 {
		s[0] = d.LastSectorTime1
	}
	if d.LastSectorTime1 > 0 && d.LastSectorTime2 > d.LastSectorTime1 {
		s[1] = d.LastSectorTime2 - d.LastSectorTime1
	}
	if d.LastSectorTime2 > 0 && d.LastLapTime > d.LastSectorTime2 {
		s[2] = d.LastLapTime - d.LastSectorTime2
	}
	return s
}

func (r *records) update(standings []model.StandingDriverData) {
	for _, d := range standings {
		rec, ok := r.drivers[d.DriverName]
		if !ok {
			rec = &driverRecords{}
			r.drivers[d.DriverName] = rec
		}
		for i, v := range lastSectors(d) {
			rec.sectors[i] = minPositive(rec.sectors[i], v)
		}
		// the best sectors computed from the lap history are individual
		// times too (BestSectorTime3 only exists then); they cover the laps
		// driven before the bot connected
		if d.BestSectorTime3 > 0 {
			for i, v := range [3]float64{d.BestSectorTime1, d.BestSectorTime2, d.BestSectorTime3} {
				rec.sectors[i] = minPositive(rec.sectors[i], v)
			}
		}
		for _, kmh := range d.TopSpeedPerLap {
			rec.top = math.Max(rec.top, kmh)
		}
	}
}

func (r *records) bests() frameBests {
	var b frameBests
	for _, rec := range r.drivers {
		for i, v := range rec.sectors {
			b.Sectors[i] = minPositive(b.Sectors[i], v)
		}
		b.Top = math.Max(b.Top, rec.top)
	}
	b.Top = math.Round(b.Top)
	b.Sectors = round3(b.Sectors)
	return b
}

// apply adds the records to the cars of a frame.
func (r *records) apply(f *frame, standings []model.StandingDriverData) {
	if !f.Running {
		return
	}
	bests := r.bests()
	f.Bests = &bests
	last := map[int][3]float64{}
	for _, d := range standings {
		last[d.SlotID] = lastSectors(d)
	}
	for i := range f.Cars {
		c := &f.Cars[i]
		c.LastSectors = round3(last[c.ID])
		if rec, ok := r.drivers[c.Name]; ok {
			c.BestSectors = round3(rec.sectors)
			c.TopSpeed = math.Round(rec.top)
		}
	}
}

func minPositive(a, b float64) float64 {
	switch {
	case b <= 0:
		return a
	case a <= 0:
		return b
	}
	return math.Min(a, b)
}

func round3(s [3]float64) [3]float64 {
	for i := range s {
		s[i] = math.Round(s[i]*1000) / 1000
	}
	return s
}
