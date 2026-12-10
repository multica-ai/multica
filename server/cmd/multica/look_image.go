package main

import (
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// pixelRect is a crop in pixels of a captured image. It is deliberately not
// image.Rectangle: callers assemble it from flags and fractions, and the
// half-open rectangle type would make every "width and height are positive"
// check read as a Min/Max comparison.
type pixelRect struct {
	x, y, w, h int
}

func rectFromFractions(f lookRect, sourceW, sourceH int) pixelRect {
	x0 := clampInt(int(math.Round(f.x*float64(sourceW))), 0, sourceW)
	y0 := clampInt(int(math.Round(f.y*float64(sourceH))), 0, sourceH)
	// A region that runs off the edge (0.95,0.95,0.2,0.2) is the common
	// mistake when the rectangle is typed by hand; return the part that exists
	// rather than reading past the capture's buffer.
	x1 := clampInt(int(math.Round((f.x+f.w)*float64(sourceW))), 0, sourceW)
	y1 := clampInt(int(math.Round((f.y+f.h)*float64(sourceH))), 0, sourceH)
	r := pixelRect{x: x0, y: y0, w: x1 - x0, h: y1 - y0}
	if r.w < 1 {
		r.w = 1
	}
	if r.h < 1 {
		r.h = 1
	}
	return r
}

// fractionsOf is the inverse of rectFromFractions, used to crop a reference
// image of a different size to the same place on its own screen.
func fractionsOf(r pixelRect, sourceW, sourceH int) lookRect {
	if sourceW <= 0 || sourceH <= 0 {
		return lookRect{w: 1, h: 1}
	}
	return lookRect{
		x: float64(r.x) / float64(sourceW),
		y: float64(r.y) / float64(sourceH),
		w: float64(r.w) / float64(sourceW),
		h: float64(r.h) / float64(sourceH),
	}
}

// clampCropRect fits a pixel region to the capture. A region measured against
// a screenshot of another device is the common case and should return what
// intersects rather than an error.
func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func clampCropRect(r pixelRect, sourceW, sourceH int) (pixelRect, error) {
	if r.x < 0 {
		r.w += r.x
		r.x = 0
	}
	if r.y < 0 {
		r.h += r.y
		r.y = 0
	}
	if r.x+r.w > sourceW {
		r.w = sourceW - r.x
	}
	if r.y+r.h > sourceH {
		r.h = sourceH - r.y
	}
	if r.w < 1 || r.h < 1 {
		return pixelRect{}, fmt.Errorf("region %d,%d %dx%d does not intersect the %dx%d capture", r.x, r.y, r.w, r.h, sourceW, sourceH)
	}
	return r, nil
}

// decodeImage reads a capture or a reference. References arrive as whatever
// the user saved them from (a screenshot is PNG, a re-saved one is often JPEG),
// so the format is sniffed rather than assumed.
func decodeImage(path string) (*image.RGBA, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	src, _, err := image.Decode(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if rgba, ok := src.(*image.RGBA); ok {
		return rgba, nil
	}
	rgba := image.NewRGBA(src.Bounds())
	drawInto(rgba, src)
	return rgba, nil
}

func drawInto(dst *image.RGBA, src image.Image) {
	b := src.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dst.Set(x-b.Min.X, y-b.Min.Y, src.At(x, y))
		}
	}
}

func cropRGBA(src *image.RGBA, r pixelRect) *image.RGBA {
	bounds := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, r.w, r.h))
	for y := 0; y < r.h; y++ {
		from := src.PixOffset(bounds.Min.X+r.x, bounds.Min.Y+r.y+y)
		to := dst.PixOffset(0, y)
		copy(dst.Pix[to:to+r.w*4], src.Pix[from:from+r.w*4])
	}
	return dst
}

// scaleToWidth resizes an image to width pixels, preserving aspect. It shrinks
// by default (--width is a ceiling) and enlarges when the caller asks for a
// width above the crop's own: a 44pt button needs the magnification to show its
// edge, and that is a decision only the caller can make.
func scaleToWidth(src *image.RGBA, width int) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if width <= 0 || sw == width || sw == 0 || sh == 0 {
		return src
	}
	dw := width
	dh := int(math.Round(float64(sh) * float64(dw) / float64(sw)))
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	scaleX := float64(sw) / float64(dw)
	scaleY := float64(sh) / float64(dh)
	for y := 0; y < dh; y++ {
		sy := (float64(y)+0.5)*scaleY - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		wy := sy - float64(y0)
		for x := 0; x < dw; x++ {
			sx := (float64(x)+0.5)*scaleX - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}
			wx := sx - float64(x0)
			p00 := src.RGBAAt(x0, y0)
			p10 := src.RGBAAt(x1, y0)
			p01 := src.RGBAAt(x0, y1)
			p11 := src.RGBAAt(x1, y1)
			blend := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-wx) + float64(b)*wx
				bottom := float64(c)*(1-wx) + float64(d)*wx
				return uint8(math.Round(top*(1-wy) + bottom*wy))
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: blend(p00.R, p10.R, p01.R, p11.R),
				G: blend(p00.G, p10.G, p01.G, p11.G),
				B: blend(p00.B, p10.B, p01.B, p11.B),
				A: blend(p00.A, p10.A, p01.A, p11.A),
			})
		}
	}
	return dst
}

const lookCompareGap = 6

// sideBySide places the reference on the left and the live capture on the
// right, padded to a common height on a neutral background.
func sideBySide(left, right *image.RGBA) *image.RGBA {
	lw, lh := left.Bounds().Dx(), left.Bounds().Dy()
	rw, rh := right.Bounds().Dx(), right.Bounds().Dy()
	height := lh
	if rh > height {
		height = rh
	}
	dst := image.NewRGBA(image.Rect(0, 0, lw+lookCompareGap+rw, height))
	// White background, neutral grey divider: neither reads as part of a
	// capture on a light or a dark screenshot.
	for y := 0; y < height; y++ {
		for x := 0; x < lw+lookCompareGap+rw; x++ {
			c := color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
			if x >= lw && x < lw+lookCompareGap {
				c = color.RGBA{R: 0xb0, G: 0xb0, B: 0xb0, A: 0xff}
			}
			dst.SetRGBA(x, y, c)
		}
	}
	copyInto(dst, left, 0, (height-lh)/2)
	copyInto(dst, right, lw+lookCompareGap, (height-rh)/2)
	return dst
}

func copyInto(dst *image.RGBA, src *image.RGBA, dx, dy int) {
	b := src.Bounds()
	for y := 0; y < b.Dy(); y++ {
		from := src.PixOffset(b.Min.X, b.Min.Y+y)
		to := dst.PixOffset(dx, dy+y)
		copy(dst.Pix[to:to+b.Dx()*4], src.Pix[from:from+b.Dx()*4])
	}
}

func writePNG(path string, img *image.RGBA) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(file, img); err != nil {
		return err
	}
	return file.Close()
}
