package livemap

import (
	"math"
	"sort"
	"strings"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
)

// The track map has no sector lines, so they are learnt from the cars: when
// a car goes from one sector to the next, the line lies between its previous
// and its current position. The median of many crossings is the line.

const (
	maxSectorSamples = 25
	// samples further apart than this (m) are too coarse, or a teleport
	maxSampleGap = 150.0
)

type xz struct{ X, Z float64 }

type carSample struct {
	sector int
	pos    xz
}

type sectorTracker struct {
	track   string
	last    map[int]carSample // by slot
	samples [3][]xz           // index k: the line where sector k+1 starts
}

// frameSectorLine is where a sector starts, in map coordinates.
type frameSectorLine struct {
	Sector int     `json:"s"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
}

func newSectorTracker() *sectorTracker { return &sectorTracker{last: map[int]carSample{}} }

// forTrack forgets the lines when the track changes.
func (t *sectorTracker) forTrack(track string) {
	if track != t.track {
		t.track = track
		t.reset()
	}
}

func (t *sectorTracker) reset() {
	t.last = map[int]carSample{}
	t.samples = [3][]xz{}
}

// sectorNumber reads rFactor 2's "SECTOR1".."SECTOR3" (0 means sector 3).
func sectorNumber(s string) int {
	s = strings.TrimSpace(strings.ToUpper(s))
	if !strings.HasPrefix(s, "SECTOR") || len(s) != 7 {
		return 0
	}
	switch s[6] {
	case '1':
		return 1
	case '2':
		return 2
	case '3', '0':
		return 3
	}
	return 0
}

func (t *sectorTracker) update(standings []model.StandingDriverData) {
	seen := map[int]bool{}
	for _, d := range standings {
		seen[d.SlotID] = true
		cur := carSample{sector: sectorNumber(d.Sector), pos: xz{d.CarPosition.X, d.CarPosition.Z}}
		prev, ok := t.last[d.SlotID]
		t.last[d.SlotID] = cur
		if !ok || cur.sector == 0 || prev.sector == 0 || d.Pitting || d.InGarageStall {
			continue
		}
		// only the next sector counts: skips and jumps back are teleports
		if cur.sector != prev.sector%3+1 {
			continue
		}
		if math.Hypot(cur.pos.X-prev.pos.X, cur.pos.Z-prev.pos.Z) > maxSampleGap {
			continue
		}
		k := cur.sector - 1
		mid := xz{(cur.pos.X + prev.pos.X) / 2, (cur.pos.Z + prev.pos.Z) / 2}
		t.samples[k] = append(t.samples[k], mid)
		if len(t.samples[k]) > maxSectorSamples {
			t.samples[k] = t.samples[k][1:]
		}
	}
	for slot := range t.last {
		if !seen[slot] {
			delete(t.last, slot)
		}
	}
}

// lines are the sector lines known so far (two crossings at least).
func (t *sectorTracker) lines(tr *trackTransform) []frameSectorLine {
	if tr == nil {
		return nil
	}
	var out []frameSectorLine
	for k, samples := range t.samples {
		if len(samples) < 2 {
			continue
		}
		xs := make([]float64, len(samples))
		zs := make([]float64, len(samples))
		for i, p := range samples {
			xs[i], zs[i] = p.X, p.Z
		}
		x, y := tr.apply(median(xs), median(zs))
		out = append(out, frameSectorLine{Sector: k + 1, X: round2(x), Y: round2(y)})
	}
	return out
}

func median(v []float64) float64 {
	sort.Float64s(v)
	n := len(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}
