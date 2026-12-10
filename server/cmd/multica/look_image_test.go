package main

import (
	"image"
	"image/color"
	"testing"
)

func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 64, A: 255})
		}
	}
	return img
}

func TestParseLookRect(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		in      string
		want    lookRect
		wantErr bool
	}{
		{name: "fractions", in: "0.7,0.02,0.2,0.1", want: lookRect{x: 0.7, y: 0.02, w: 0.2, h: 0.1}},
		{name: "pixels", in: "900, 80 ,300,240", want: lookRect{x: 900, y: 80, w: 300, h: 240}},
		{name: "negative origin", in: "-20,-10,300,200", want: lookRect{x: -20, y: -10, w: 300, h: 200}},
		{name: "three parts", in: "1,2,3", wantErr: true},
		{name: "not a number", in: "a,2,3,4", wantErr: true},
		{name: "no area", in: "10,10,0,40", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseLookRect(tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if got != tc.want {
				t.Fatalf("rect = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLookCropRectFractionsAndPixels(t *testing.T) {
	t.Parallel()
	crop, err := lookCropRect(lookRect{x: 0.5, y: 0.25, w: 0.25, h: 0.5}, true, lookRect{}, 1170, 2532)
	if err != nil {
		t.Fatal(err)
	}
	want := pixelRect{x: 585, y: 633, w: 293, h: 1266}
	if crop != want {
		t.Fatalf("crop = %+v, want %+v", crop, want)
	}

	// A pixel region measured on another device is clamped to the capture.
	crop, err = lookCropRect(lookRect{}, false, lookRect{x: -10, y: -10, w: 200, h: 200}, 120, 100)
	if err != nil {
		t.Fatal(err)
	}
	if crop != (pixelRect{x: 0, y: 0, w: 120, h: 100}) {
		t.Fatalf("clamped crop = %+v", crop)
	}

	if _, err := lookCropRect(lookRect{}, false, lookRect{x: 500, y: 500, w: 100, h: 100}, 120, 100); err == nil {
		t.Fatal("a region entirely outside the capture must fail")
	}
	if _, err := lookCropRect(lookRect{x: 1, y: 0, w: 0.1, h: 0.1}, true, lookRect{}, 120, 100); err == nil {
		t.Fatal("a fraction origin at 1 is outside the screen")
	}
}

// A hand-typed rectangle can run past the screen edge. Reading past the last
// row would index outside the image buffer, so the conversion clamps.
func TestRectFromFractionsClampsToCapture(t *testing.T) {
	t.Parallel()
	r := rectFromFractions(lookRect{x: 0.95, y: 0.95, w: 0.2, h: 0.2}, 1000, 500)
	if r.x+r.w > 1000 || r.y+r.h > 500 {
		t.Fatalf("rect %+v runs past the 1000x500 capture", r)
	}
	if r.w < 1 || r.h < 1 {
		t.Fatalf("clamped rect has no area: %+v", r)
	}
}

func TestFractionRectRoundTrip(t *testing.T) {
	t.Parallel()
	src := lookRect{x: 0.1, y: 0.2, w: 0.3, h: 0.4}
	r := rectFromFractions(src, 1000, 2000)
	back := fractionsOf(r, 1000, 2000)
	if diff := back.x - src.x; diff > 0.01 || diff < -0.01 {
		t.Fatalf("x = %v, want %v", back.x, src.x)
	}
	if diff := back.h - src.h; diff > 0.01 || diff < -0.01 {
		t.Fatalf("h = %v, want %v", back.h, src.h)
	}
}

func TestCropRGBACopiesPixels(t *testing.T) {
	t.Parallel()
	src := testImage(20, 10)
	crop := cropRGBA(src, pixelRect{x: 5, y: 2, w: 4, h: 3})
	if crop.Bounds().Dx() != 4 || crop.Bounds().Dy() != 3 {
		t.Fatalf("crop size = %v", crop.Bounds())
	}
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			want := src.RGBAAt(x+5, y+2)
			if got := crop.RGBAAt(x, y); got != want {
				t.Fatalf("pixel %d,%d = %v, want %v", x, y, got, want)
			}
		}
	}
}

func TestScaleToWidth(t *testing.T) {
	t.Parallel()
	src := testImage(400, 200)

	shrunk := scaleToWidth(src, 100)
	if shrunk.Bounds().Dx() != 100 || shrunk.Bounds().Dy() != 50 {
		t.Fatalf("shrunk to %v, want 100x50", shrunk.Bounds())
	}

	ZOOMED := scaleToWidth(src, 800)
	if ZOOMED.Bounds().Dx() != 800 || ZOOMED.Bounds().Dy() != 400 {
		t.Fatalf("zoomed to %v, want 800x400", ZOOMED.Bounds())
	}

	if same := scaleToWidth(src, 400); same != src {
		t.Fatal("a request equal to the source width must not resample")
	}
	if same := scaleToWidth(src, 0); same != src {
		t.Fatal("width 0 means no scaling")
	}
}

func TestSideBySidePadsToCommonHeight(t *testing.T) {
	t.Parallel()
	left := testImage(100, 50)
	right := testImage(80, 70)
	out := sideBySide(left, right)
	if out.Bounds().Dx() != 100+lookCompareGap+80 {
		t.Fatalf("width = %d", out.Bounds().Dx())
	}
	if out.Bounds().Dy() != 70 {
		t.Fatalf("height = %d, want the taller half", out.Bounds().Dy())
	}
	// The short half is centred: its first row is background, not capture.
	if got := out.RGBAAt(0, 0); got != (color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}) {
		t.Fatalf("top-left = %v, want background", got)
	}
	if got := out.RGBAAt(0, 10); got != left.RGBAAt(0, 0) {
		t.Fatalf("left half not drawn at its centred offset: %v", got)
	}
	// The divider is grey in every row.
	if got := out.RGBAAt(100, 35); got != (color.RGBA{R: 0xb0, G: 0xb0, B: 0xb0, A: 0xff}) {
		t.Fatalf("divider = %v", got)
	}
}
