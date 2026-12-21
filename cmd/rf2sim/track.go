package main

import (
	"errors"
	"math"
	"sort"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/layout"
)

type pt struct{ X, Z float64 }

// track is the racing line of an AIW file with a speed profile: cars go
// slower in corners, brake before them and accelerate out of them.
type track struct {
	pts    []pt
	cum    []float64 // distance to each point; len(pts)+1, the last is the lap length
	speed  []float64 // relative speed at each point, in (0, 1]
	tcum   []float64 // time to reach each point at a top speed of 1 m/s
	length float64
}

const (
	minCornerFactor = 0.36  // relative speed in the tightest corners
	fastRadius      = 450.0 // m: corners at least this wide are taken flat out
	accelPerMeter   = 0.004 // max relative speed gained per meter
	brakePerMeter   = 0.009 // max relative speed lost per meter
)

func newTrack(aiw layout.AIW) (*track, error) {
	var pts []pt
	for _, p := range aiw {
		if p.Type == 0 {
			pts = append(pts, pt{p.X, p.Z})
		}
	}
	n := len(pts)
	if n < 10 {
		return nil, errors.New("the AIW has too few racing line points")
	}
	t := &track{pts: pts, cum: make([]float64, n+1), speed: make([]float64, n), tcum: make([]float64, n+1)}
	seg := make([]float64, n)
	for i := range pts {
		seg[i] = dist(pts[i], pts[(i+1)%n])
		t.cum[i+1] = t.cum[i] + seg[i]
	}
	t.length = t.cum[n]

	// corner speed from the radius over a window of points
	const w = 4
	for i := range pts {
		a, b, c := pts[(i-w+n)%n], pts[i], pts[(i+w)%n]
		h1 := math.Atan2(b.Z-a.Z, b.X-a.X)
		h2 := math.Atan2(c.Z-b.Z, c.X-b.X)
		turn := math.Abs(math.Remainder(h2-h1, 2*math.Pi))
		f := 1.0
		if turn > 1e-6 {
			radius := (dist(a, b) + dist(b, c)) / 2 / turn
			f = math.Sqrt(radius / fastRadius)
		}
		t.speed[i] = math.Max(minCornerFactor, math.Min(1, f))
	}
	// acceleration and braking limits; the lap is a loop, so go round twice
	for pass := 0; pass < 2; pass++ {
		for k := 1; k <= n; k++ {
			i, prev := k%n, k-1
			t.speed[i] = math.Min(t.speed[i], t.speed[prev]+accelPerMeter*seg[prev])
		}
		for k := n - 1; k >= 0; k-- {
			next := (k + 1) % n
			t.speed[k] = math.Min(t.speed[k], t.speed[next]+brakePerMeter*seg[k])
		}
	}
	for i := range pts {
		v := (t.speed[i] + t.speed[(i+1)%n]) / 2
		t.tcum[i+1] = t.tcum[i] + seg[i]/v
	}
	return t, nil
}

func dist(a, b pt) float64 { return math.Hypot(b.X-a.X, b.Z-a.Z) }

// lapTime is the time of a flying lap at a top speed of 1 m/s.
func (t *track) lapTime() float64 { return t.tcum[len(t.pts)] }

// at returns the distance into the lap reached after tau (time at 1 m/s).
func (t *track) at(tau float64) float64 {
	tau = math.Mod(tau, t.lapTime())
	i := sort.SearchFloat64s(t.tcum, tau)
	if i > 0 {
		i--
	}
	k := (tau - t.tcum[i]) / (t.tcum[i+1] - t.tcum[i])
	return t.cum[i] + k*(t.cum[i+1]-t.cum[i])
}

// timeTo is the time (at 1 m/s) to reach a distance into the lap.
func (t *track) timeTo(d float64) float64 {
	i, k := t.segment(d)
	return t.tcum[i] + k*(t.tcum[i+1]-t.tcum[i])
}

// pos and speedAt give the point and the relative speed at a distance.
func (t *track) pos(d float64) pt {
	i, k := t.segment(d)
	a, b := t.pts[i], t.pts[(i+1)%len(t.pts)]
	return pt{a.X + (b.X-a.X)*k, a.Z + (b.Z-a.Z)*k}
}

func (t *track) speedAt(d float64) float64 {
	i, k := t.segment(d)
	return t.speed[i] + (t.speed[(i+1)%len(t.pts)]-t.speed[i])*k
}

func (t *track) segment(d float64) (int, float64) {
	d = math.Mod(d, t.length)
	if d < 0 {
		d += t.length
	}
	i := sort.SearchFloat64s(t.cum, d)
	if i > 0 {
		i--
	}
	if i >= len(t.pts) {
		i = len(t.pts) - 1
	}
	return i, (d - t.cum[i]) / (t.cum[i+1] - t.cum[i])
}
