package vision

import (
	"image"
	"image/color"
	"math"
	"testing"

	"gocv.io/x/gocv"
)

const (
	december = "../../testdata/schedules/21.12.2026-28.12.2026_page-0001-1.jpg"
	august   = "../../testdata/schedules/24.08.2026-31.08.2026_page-0001.jpg"
)

// Splits are the middle of the blank strip between the two rules, read off the
// native 1755x1240 sheets: December 653/666, August 593/608.
func TestSegmentBandsAtAnyResolution(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sheet string
		blank image.Rectangle // native area painted white before scaling
		scale float64
		split float64 // native y of the band split, 0 for a single band
	}{
		{"december native", december, image.Rectangle{}, 1, 659.5},
		{"december x2", december, image.Rectangle{}, 2, 659.5},
		{"december x2.5", december, image.Rectangle{}, 2.5, 659.5}, // the pair is 13 px apart, so x2 stays below 30
		{"december x0.75", december, image.Rectangle{}, 0.75, 659.5},
		{"august native", august, image.Rectangle{}, 1, 600.5},
		{"august x2", august, image.Rectangle{}, 2, 600.5},
		{"august x0.75", august, image.Rectangle{}, 0.75, 600.5},
		// One band of the August sheet, with the rule pair left at its edge.
		{"august upper band native", august, image.Rect(0, 611, 1755, 1240), 1, 0},
		{"august upper band x2", august, image.Rect(0, 611, 1755, 1240), 2, 0},
		{"august upper band x0.75", august, image.Rect(0, 611, 1755, 1240), 0.75, 0},
		{"august lower band native", august, image.Rect(0, 0, 1755, 591), 1, 0},
		{"august lower band x2", august, image.Rect(0, 0, 1755, 591), 2, 0},
		{"august lower band x0.75", august, image.Rect(0, 0, 1755, 591), 0.75, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := gocv.IMRead(tc.sheet, gocv.IMReadColor)
			defer img.Close()
			if img.Empty() {
				t.Fatalf("cannot read %s", tc.sheet)
			}
			if !tc.blank.Empty() {
				gocv.Rectangle(&img, tc.blank, color.RGBA{255, 255, 255, 255}, -1)
			}
			if tc.scale != 1 {
				gocv.Resize(img, &img, image.Point{}, tc.scale, tc.scale, gocv.InterpolationArea)
			}
			tops := bandTops(New(Config{}).segmentBands(img))
			if tc.split == 0 {
				if len(tops) != 1 {
					t.Fatalf("got bands starting at %v, want 1 band", tops)
				}
				return
			}
			if len(tops) != 2 {
				t.Fatalf("got bands starting at %v, want 2 bands", tops)
			}
			if want := tc.split * tc.scale; math.Abs(float64(tops[1])-want) > 2*tc.scale {
				t.Errorf("bands split at y=%d, want %.0f", tops[1], want)
			}
		})
	}
}

// bandTops lists where each band starts: segmentBands returns either
// full-height columns plus band ends, or one set of columns per band.
func bandTops(cols []Column, ends []int) []int {
	var tops []int
	for _, c := range cols {
		if len(tops) == 0 || c.Rect.Min.Y > tops[len(tops)-1] {
			tops = append(tops, c.Rect.Min.Y)
		}
	}
	if len(ends) > 0 {
		tops = append(tops, ends[:len(ends)-1]...)
	}
	return tops
}
