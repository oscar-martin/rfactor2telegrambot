package main

import (
	"crypto/sha1"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

// rFactor 2 game phases used by the simulator.
const (
	phaseGreen       = 5
	phaseSessionOver = 8
)

const (
	pitLoss         = 24.0 // s stopped in the pit box
	gridSpacing     = 9.0  // m between cars on the grid
	overPause       = 30.0 // s between the end of a session and the next one
	leaveAfter      = 3    // laps after which the rejoining driver leaves
	offlineFor      = 20.0 // s the rejoining driver stays out
	firstRejoinSlot = 10
)

type config struct {
	ServerName string
	TrackID    string
	TrackName  string
	Sessions   []string
	Length     float64 // s per session
	BaseLap    float64 // s: lap time of the fastest driver
	Drivers    int
	Seed       int64
}

// lapRec is one completed lap, as the standings history reports it.
type lapRec struct {
	time, s1, s2 float64 // s1 and s2 are cumulative, as in rFactor 2
	pos          int
	pitting      bool
}

// stint is the time a driver spends in one slot.
type stint struct {
	slot int
	laps []lapRec
}

type driver struct {
	name, num, team, vehicle, carID, class string
	pace                                   float64 // 1 for the fastest driver
	rejoins                                bool    // leaves once and comes back in a new slot
	role                                   string  // in races: roleRetires, roleRepairs or roleDisconnects

	online       bool
	offlineUntil float64
	stints       []stint
	lapsBefore   int // laps completed in earlier stints

	lapStart   float64 // event time the current lap started
	lapScale   float64 // >= 1: how much slower than ideal this lap is
	lapPit     float64 // s stopped in the pits at the start of this lap
	finished   bool
	retired    bool    // DNF: stopped on track
	gone       bool    // disconnected and never back
	finishedAt float64 // event time the driver took the chequered flag

	best, bestS1, bestS2 float64
	last, lastS1, lastS2 float64
	pitstops             int

	d, v float64 // distance into the lap and speed (m/s)
	pos  int
}

func (dr *driver) slot() int      { return dr.stints[len(dr.stints)-1].slot }
func (dr *driver) laps() int      { return len(dr.stints[len(dr.stints)-1].laps) }
func (dr *driver) totalLaps() int { return dr.lapsBefore + dr.laps() }
func (dr *driver) progress(L float64) float64 {
	return float64(dr.totalLaps()) + dr.d/L
}

// sim is a whole rFactor 2 event: sessions one after the other, cars going
// round with lap times, sectors, pit stops and a driver who rejoins. Each
// race also has a retirement, a lapped car (a long stop for repairs) and a
// driver who disconnects for good.
type sim struct {
	cfg      config
	tr       *track
	rng      *rand.Rand
	vmax     float64 // m/s top speed of the fastest driver
	drivers  []*driver
	session  int
	et       float64 // event time of the session
	phase    int
	overAt   float64
	nextSlot int
	rejoined bool
}

var names = []struct{ name, team string }{
	{"Carlos Ortega", "Escudería Sol"}, {"Lucía Navarro", "Escudería Sol"},
	{"Marcos Delgado", "Team Brisa"}, {"Elena Fuentes", "Team Brisa"},
	{"Javier Moreno", "Racing Norte"}, {"Sara Iglesias", "Racing Norte"},
	{"Diego Romero", "Motor Sur"}, {"Paula Castro", "Motor Sur"},
	{"Hugo Serrano", "Garaje Este"}, {"Irene Molina", "Garaje Este"},
	{"Álvaro Núñez", "Oeste GP"}, {"Nuria Peña", "Oeste GP"},
	{"Rubén Cano", "Equipo Faro"}, {"Marta Gil", "Equipo Faro"},
	{"Sergio León", "Pista Azul"}, {"Clara Vidal", "Pista Azul"},
	{"Iván Prieto", "Curva Roja"}, {"Laura Ibáñez", "Curva Roja"},
	{"Pablo Herrero", "Box Verde"}, {"Alba Lozano", "Box Verde"},
}

func newSim(cfg config, tr *track) *sim {
	if cfg.Drivers < 1 {
		cfg.Drivers = 1
	}
	if cfg.Drivers > len(names) {
		cfg.Drivers = len(names)
	}
	s := &sim{cfg: cfg, tr: tr, rng: rand.New(rand.NewSource(cfg.Seed))}
	s.vmax = tr.lapTime() / cfg.BaseLap
	for i := 0; i < cfg.Drivers; i++ {
		id := sha1.Sum([]byte(names[i].team))
		s.drivers = append(s.drivers, &driver{
			name:    names[i].name,
			team:    names[i].team,
			num:     strconv.Itoa(i*3 + 2),
			class:   "GT3",
			vehicle: names[i].team + " #" + strconv.Itoa(i*3+2),
			carID:   fmt.Sprintf("%x", id[:8]),
			pace:    1 - 0.0035*float64(i) - 0.002*s.rng.Float64(),
			rejoins: i == 2,
			role:    raceRole(i, cfg.Drivers),
		})
	}
	s.startSession(0)
	return s
}

// Race incidents, given to the drivers at the back so the leaders stay clean.
const (
	roleRetires     = "retires"
	roleRepairs     = "repairs"
	roleDisconnects = "disconnects"
	repairsLoss     = 1.3 // lap times lost in the pits by the lapped car
)

func raceRole(i, n int) string {
	if n < 7 {
		return ""
	}
	switch i {
	case n - 2:
		return roleRetires
	case n - 4:
		return roleRepairs
	case n - 6:
		return roleDisconnects
	}
	return ""
}

func (s *sim) name() string { return s.cfg.Sessions[s.session] }

func (s *sim) isRace() bool {
	n := s.name()
	return len(n) >= 4 && n[:4] == "RACE"
}

func (s *sim) startSession(i int) {
	s.session = i % len(s.cfg.Sessions)
	s.et, s.phase, s.overAt = 0, phaseGreen, 0
	s.nextSlot, s.rejoined = firstRejoinSlot, false
	for k, dr := range s.drivers {
		*dr = driver{name: dr.name, num: dr.num, team: dr.team, vehicle: dr.vehicle, carID: dr.carID,
			class: dr.class, pace: dr.pace, rejoins: dr.rejoins, role: dr.role}
		dr.online = true
		dr.stints = []stint{{slot: k}}
		dr.best, dr.bestS1, dr.bestS2, dr.last, dr.lastS1, dr.lastS2 = -1, -1, -1, -1, -1, -1
		// races start together from the grid; practice cars leave the pits in turn
		dr.lapStart = 4 * float64(k)
		if s.isRace() {
			dr.lapStart = 0.25 * float64(k)
		}
		dr.lapScale = s.newLapScale()
		dr.d = s.tr.length - gridSpacing*float64(k+1)
	}
	s.order()
}

// newLapScale draws how much slower than ideal a lap is: a little noise and
// now and then a mistake.
func (s *sim) newLapScale() float64 {
	scale := 1 + math.Abs(s.rng.NormFloat64())*0.004
	if s.rng.Float64() < 0.06 {
		scale += 0.01 + 0.03*s.rng.Float64()
	}
	return scale
}

// ideal is the flying lap of a driver at scale 1, in seconds.
func (s *sim) ideal(dr *driver) float64 { return s.tr.lapTime() / (s.vmax * dr.pace) }

func (s *sim) lapDuration(dr *driver) float64 { return dr.lapPit + s.ideal(dr)*dr.lapScale }

// sectorTimes are the cumulative times to the end of sectors 1 and 2.
func (s *sim) sectorTimes(dr *driver) (float64, float64) {
	k := dr.lapScale / (s.vmax * dr.pace)
	return dr.lapPit + s.tr.timeTo(s.tr.length/3)*k, dr.lapPit + s.tr.timeTo(2*s.tr.length/3)*k
}

func (s *sim) step(dt float64) {
	s.et += dt
	if s.phase == phaseSessionOver {
		if s.et-s.overAt >= overPause {
			s.startSession(s.session + 1)
		}
		return
	}
	if !s.isRace() && s.et >= s.cfg.Length {
		s.endSession()
		return
	}
	for _, dr := range s.drivers {
		s.move(dr)
	}
	if s.isRace() && s.et >= s.cfg.Length {
		done := true
		for _, dr := range s.drivers {
			if dr.online && !dr.finished && !dr.retired {
				done = false
			}
		}
		if done || s.et >= s.cfg.Length+2*s.cfg.BaseLap {
			s.endSession()
			return
		}
	}
	s.order()
}

func (s *sim) endSession() {
	s.phase, s.overAt = phaseSessionOver, s.et
	for _, dr := range s.drivers {
		dr.v = 0
	}
}

func (s *sim) move(dr *driver) {
	if s.isRace() && dr.online && !dr.finished && !dr.retired {
		switch {
		case dr.role == roleRetires && s.et >= 0.4*s.cfg.Length:
			dr.retired, dr.v = true, 0
			return
		case dr.role == roleDisconnects && s.et >= 0.5*s.cfg.Length:
			dr.online, dr.gone = false, true
			return
		}
	}
	if dr.retired {
		dr.v = 0
		return
	}
	if !dr.online {
		if !dr.gone && s.et >= dr.offlineUntil {
			s.rejoin(dr)
		}
		return
	}
	if dr.finished || s.et < dr.lapStart {
		dr.v = 0
		return
	}
	for s.et-dr.lapStart >= s.lapDuration(dr) {
		s.completeLap(dr)
		if dr.finished {
			dr.d, dr.v = 0, 0
			return
		}
	}
	t := s.et - dr.lapStart
	if t < dr.lapPit {
		dr.d, dr.v = 0, 0
		return
	}
	v := s.vmax * dr.pace / dr.lapScale
	dr.d = s.tr.at((t - dr.lapPit) * v)
	dr.v = v * s.tr.speedAt(dr.d)

	// the rejoining driver leaves once, halfway through a lap
	if dr.rejoins && !s.rejoined && dr.laps() >= leaveAfter && dr.d > s.tr.length/2 {
		s.rejoined = true
		dr.online, dr.offlineUntil = false, s.et+offlineFor
	}
}

func (s *sim) completeLap(dr *driver) {
	s1, s2 := s.sectorTimes(dr)
	lap := lapRec{time: s.lapDuration(dr), s1: s1, s2: s2, pos: dr.pos, pitting: dr.lapPit > 0}
	cur := &dr.stints[len(dr.stints)-1]
	cur.laps = append(cur.laps, lap)
	dr.last, dr.lastS1, dr.lastS2 = lap.time, lap.s1, lap.s2
	if dr.best < 0 || lap.time < dr.best {
		dr.best, dr.bestS1, dr.bestS2 = lap.time, lap.s1, lap.s2
	}
	if dr.lapPit > 0 {
		dr.pitstops++
	}
	dr.lapStart += lap.time
	dr.lapScale = s.newLapScale()
	dr.lapPit = 0
	// one stop every 6 laps, staggered between drivers
	if (dr.totalLaps()+dr.pitOffset())%6 == 0 {
		dr.lapPit = pitLoss
	}
	if s.isRace() && dr.role == roleRepairs && dr.totalLaps() == 1 {
		dr.lapPit = repairsLoss * s.cfg.BaseLap
	}
	if s.isRace() && s.et >= s.cfg.Length {
		dr.finished, dr.finishedAt = true, dr.lapStart
	}
}

func (dr *driver) pitOffset() int { n, _ := strconv.Atoi(dr.num); return n % 6 }

// rejoin brings the driver back in a new slot: rFactor 2 counts laps, best
// and last times from zero again.
func (s *sim) rejoin(dr *driver) {
	dr.online = true
	dr.lapsBefore += dr.laps()
	dr.stints = append(dr.stints, stint{slot: s.nextSlot})
	s.nextSlot++
	dr.lapStart, dr.lapPit, dr.lapScale = s.et, 0, s.newLapScale()
	dr.pitstops = 0
	dr.best, dr.bestS1, dr.bestS2, dr.last, dr.lastS1, dr.lastS2 = -1, -1, -1, -1, -1, -1
	dr.d, dr.v = 0, 0
}

// order sets the positions: by distance in races, by best lap otherwise.
func (s *sim) order() {
	var on []*driver
	for _, dr := range s.drivers {
		if dr.online {
			on = append(on, dr)
		}
	}
	L := s.tr.length
	sort.SliceStable(on, func(i, j int) bool {
		a, b := on[i], on[j]
		if s.isRace() {
			if a.retired != b.retired {
				return b.retired
			}
			pa, pb := a.progress(L), b.progress(L)
			if a.finished && b.finished && pa == pb {
				return a.finishedAt < b.finishedAt
			}
			return pa > pb
		}
		if (a.best > 0) != (b.best > 0) {
			return a.best > 0
		}
		if a.best > 0 {
			return a.best < b.best
		}
		return a.slot() < b.slot()
	})
	for i, dr := range on {
		dr.pos = i + 1
	}
}

func (s *sim) online() []*driver {
	var on []*driver
	for _, dr := range s.drivers {
		if dr.online {
			on = append(on, dr)
		}
	}
	sort.Slice(on, func(i, j int) bool { return on[i].pos < on[j].pos })
	return on
}

func (s *sim) sector(d float64) string {
	switch {
	case d < s.tr.length/3:
		return "SECTOR1"
	case d < 2*s.tr.length/3:
		return "SECTOR2"
	}
	return "SECTOR3"
}

func (s *sim) standings() []model.StandingDriverData {
	on := s.online()
	L := s.tr.length
	avg := L / s.cfg.BaseLap // m/s, to turn distance gaps into time
	out := make([]model.StandingDriverData, 0, len(on))
	for i, dr := range on {
		p := s.tr.pos(dr.d)
		heading := s.tr.pos(dr.d + 2)
		vx, vz := heading.X-p.X, heading.Z-p.Z
		if n := math.Hypot(vx, vz); n > 0 {
			vx, vz = vx/n*dr.v, vz/n*dr.v
		}
		t := s.et - dr.lapStart
		cs1, cs2 := -1.0, -1.0
		if t > 0 && !dr.finished {
			s1, s2 := s.sectorTimes(dr)
			if t >= s1 {
				cs1 = s1
			}
			if t >= s2 {
				cs2 = s2
			}
		}
		sd := model.StandingDriverData{
			SlotID:             dr.slot(),
			DriverName:         dr.name,
			VehicleName:        dr.vehicle,
			VehicleFilename:    dr.vehicle,
			FullTeamName:       dr.team,
			CarNumber:          dr.num,
			CarClass:           dr.class,
			CarID:              dr.carID,
			LapsCompleted:      dr.laps(),
			Sector:             s.sector(dr.d),
			FinishStatus:       "FSTAT_NONE",
			LapDistance:        dr.d,
			BestLapTime:        dr.best,
			BestSectorTime1:    dr.bestS1,
			BestSectorTime2:    dr.bestS2,
			LastLapTime:        dr.last,
			LastSectorTime1:    dr.lastS1,
			LastSectorTime2:    dr.lastS2,
			CurrentSectorTime1: cs1,
			CurrentSectorTime2: cs2,
			Pitstops:           dr.pitstops,
			Pitting:            s.phase == phaseGreen && !dr.finished && !dr.retired && t >= 0 && t < dr.lapPit,
			Position:           dr.pos,
			LapStartET:         dr.lapStart,
			TimeIntoLap:        math.Max(0, t),
			EstimatedLapTime:   s.ideal(dr),
			CarPosition:        model.CarPosition{X: p.X, Z: p.Z},
			CarVelocity:        model.CarVelocity{X: vx, Z: vz, Velocity: dr.v},
			PitState:           "NONE",
			Flag:               "GREEN",
			ServerScored:       true,
			InControl:          2,
		}
		if sd.Pitting {
			sd.PitState = "STOPPED"
		}
		if dr.finished {
			sd.FinishStatus = "FSTAT_FINISHED"
		}
		if dr.retired {
			sd.FinishStatus = "FSTAT_DNF"
		}
		if s.isRace() && i > 0 {
			lead, prev := on[0].progress(L), on[i-1].progress(L)
			me := dr.progress(L)
			sd.TimeBehindLeader = (lead - me) * L / avg
			sd.LapsBehindLeader = math.Floor(lead - me)
			sd.TimeBehindNext = (prev - me) * L / avg
			sd.LapsBehindNext = math.Floor(prev - me)
			// after the flag the gaps are the differences at the line
			if dr.finished && on[0].finished && sd.LapsBehindLeader == 0 {
				sd.TimeBehindLeader = dr.finishedAt - on[0].finishedAt
			}
			if dr.finished && on[i-1].finished && sd.LapsBehindNext == 0 {
				sd.TimeBehindNext = dr.finishedAt - on[i-1].finishedAt
			}
		} else if !s.isRace() && i > 0 && dr.best > 0 && on[0].best > 0 {
			sd.TimeBehindLeader = dr.best - on[0].best
			if on[i-1].best > 0 {
				sd.TimeBehindNext = dr.best - on[i-1].best
			}
		}
		out = append(out, sd)
	}
	return out
}

// history is the standingsHistory body: per slot, an entry with TotalLaps 0
// and then one entry per completed lap.
func (s *sim) history() map[string][]model.StandingHistoryDriverData {
	out := map[string][]model.StandingHistoryDriverData{}
	for _, dr := range s.drivers {
		for _, st := range dr.stints {
			entries := []model.StandingHistoryDriverData{{
				DriverName: dr.name, SlotID: st.slot, VehicleName: dr.vehicle, CarClass: dr.class,
				LapTime: -1, SectorTime1: -1, SectorTime2: -1, FinishStatus: "FSTAT_NONE", Position: dr.pos,
			}}
			for n, lap := range st.laps {
				entries = append(entries, model.StandingHistoryDriverData{
					DriverName: dr.name, SlotID: st.slot, VehicleName: dr.vehicle, CarClass: dr.class,
					LapTime: lap.time, SectorTime1: lap.s1, SectorTime2: lap.s2, TotalLaps: float64(n + 1),
					Position: lap.pos, Pitting: lap.pitting, FinishStatus: "FSTAT_NONE",
				})
			}
			out[strconv.Itoa(st.slot)] = entries
		}
	}
	return out
}

func (s *sim) sessionInfo() model.SessionInfo {
	flags := []string{"GREEN", "GREEN", "GREEN"}
	// a yellow flag in sector 2 for 15 s every 3 minutes
	if s.phase == phaseGreen && math.Mod(s.et, 180) > 165 {
		flags[1] = "YELLOW"
	}
	return model.SessionInfo{
		ServerName:       s.cfg.ServerName,
		TrackName:        s.cfg.TrackName,
		Session:          s.name(),
		CurrentEventTime: s.et,
		EndEventTime:     s.cfg.Length,
		LapDistance:      s.tr.length,
		NumberOfVehicles: len(s.online()),
		GamePhase:        s.phase,
		SectorFlag:       flags,
		InRealtime:       true,
		AmbientTemp:      22,
		TrackTemp:        31,
		MaxPlayers:       30,
		GameMode:         "MULTIPLAYER",
	}
}
