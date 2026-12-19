package livemap

import (
	"math"

	"github.com/llgcode/draw2d"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/layout"
)

// trackTransform maps rFactor2 world coordinates (x, z) to the coordinates of
// the track SVG built by layout.BuildLayoutSVG. It applies the same steps as
// the drawing code (scale + offset, flip Y, optional 90° rotation), but the
// matrix is computed once per session instead of once per car and frame.
type trackTransform struct {
	scale   float64
	offsetX float64
	offsetZ float64
	m       draw2d.Matrix
}

func newTrackTransform(md layout.SvgMetadata, scaleFactor float64) trackTransform {
	height := float64(md.Rect.Max.Y)

	m := draw2d.NewIdentityMatrix()
	// invertY: flip the image around the Y axis
	m.Translate(0, height)
	m.Scale(1.0, -1.0)
	if md.Rotate {
		m.Rotate(math.Pi / 2)
		f := md.Width / md.Height
		m.Translate(0, -f*height)
	}

	return trackTransform{
		scale:   1.0 - scaleFactor,
		offsetX: md.OffsetX,
		offsetZ: md.OffsetZ,
		m:       m,
	}
}

// apply returns the SVG coordinates of a world position.
func (t trackTransform) apply(x, z float64) (float64, float64) {
	return t.m.TransformPoint(x*t.scale+t.offsetX, z*t.scale+t.offsetZ)
}
