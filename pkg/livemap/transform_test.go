package livemap

import (
	"image"
	"math"
	"testing"

	"github.com/llgcode/draw2d"
	"github.com/llgcode/draw2d/draw2dsvg"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/layout"
)

// legacyTransform is the previous implementation, which used a draw2d
// GraphicContext for every car on every frame. Kept here as the reference.
func legacyTransform(gc draw2d.GraphicContext, md layout.SvgMetadata, dataX, dataZ, factor float64) (float64, float64) {
	gc.Save()
	gc.MoveTo(dataX*(1.0-factor)+md.OffsetX, dataZ*(1.0-factor)+md.OffsetZ)
	gc.Translate(0, float64(md.Rect.Max.Y))
	gc.Scale(1.0, -1.0)
	if md.Rotate {
		gc.Rotate(math.Pi / 2)
		f := md.Width / md.Height
		gc.Translate(0, -f*float64(md.Rect.Max.Y))
	}
	x, y := gc.LastPoint()
	lp := []float64{x, y}
	m := gc.GetMatrixTransform()
	m.Transform(lp)
	gc.Restore()
	return lp[0], lp[1]
}

func TestTrackTransformMatchesLegacy(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		md := layout.SvgMetadata{OffsetX: 123.4, OffsetZ: -56.7, Rotate: rotate, Width: 1800, Height: 950}
		md.Rect = image.Rect(0, 0, int(md.Width), int(md.Height))
		gc := draw2dsvg.NewGraphicContext(draw2dsvg.NewSvg())
		tr := newTrackTransform(md, layout.ScaleSVG)

		for _, p := range [][2]float64{{0, 0}, {100, -200}, {-1500.5, 2300.25}, {987.6, 54.3}} {
			wantX, wantY := legacyTransform(gc, md, p[0], p[1], layout.ScaleSVG)
			gotX, gotY := tr.apply(p[0], p[1])
			if math.Abs(gotX-wantX) > 1e-9 || math.Abs(gotY-wantY) > 1e-9 {
				t.Errorf("rotate=%v point %v: got (%f, %f), want (%f, %f)", rotate, p, gotX, gotY, wantX, wantY)
			}
		}
	}
}
