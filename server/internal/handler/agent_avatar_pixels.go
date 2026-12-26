package handler

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
)

// Version 1 artwork. Each layer is 16 cells wide, with spaces for transparency.
// Palette order: background, shell, shade, mask, highlight, accent, white, trim.
// Keep the art and ordering stable. Existing URLs address these parts by index.
const robotColors = ".BSMHYWR"

var robotHeads = [...][13]string{
	{
		"                ",
		"   SB      BS   ",
		"   SBB    BBS   ",
		"   BBBBBBBBBB   ",
		"  BBBHHHBBBBBB  ",
		"  BBBBBBBBBBBB  ",
		" BBBBBBBBBBBBBB ",
		" BBBBBBBBBBBBBB ",
		" BBBBBBBBBBBBBB ",
		" BBBBBBBBBBBBBB ",
		"  BBBBBBBBBBBB  ",
		"   SSSSSSSSSS   ",
		"     SSSSSS     ",
	},
	{
		"       HB       ",
		"       BB       ",
		"       MM       ",
		"     BBBBBB     ",
		"   BBHHHBBBBB   ",
		"  BBBBBBBBBBBB  ",
		" MSBBBBBBBBBBSM ",
		" MSBBBBBBBBBBSM ",
		" MSBBBBBBBBBBSM ",
		" SSBBBBBBBBBBSS ",
		"  BBBBBBBBBBBB  ",
		"   SSSSSSSSSS   ",
		"     SSSSSS     ",
	},
	{
		"                ",
		"    BB    BB    ",
		"   BHHB  BHHB   ",
		"   BBBBBBBBBB   ",
		"   BBBBBBBBBB   ",
		"  BBBBBBBBBBBB  ",
		"  BBBBBBBBBBBB  ",
		" BBBBBBBBBBBBBB ",
		" BBBBBBBBBBBBBB ",
		" BBBBBBBBBBBBBB ",
		"  BBBBBBBBBBBB  ",
		"    SSSSSSSS    ",
		"     SSSSSS     ",
	},
	{
		"    BB    BB    ",
		"    BB    BB    ",
		"    SS    SS    ",
		"    SBBBBBBS    ",
		"    BHHHBBBB    ",
		"   BBBBBBBBBB   ",
		" SBBBBBBBBBBBBS ",
		" SBBBBBBBBBBBBS ",
		" SBBBBBBBBBBBBS ",
		" SBBBBBBBBBBBBS ",
		"  BBBBBBBBBBBB  ",
		"   SSSSSSSSSS   ",
		"     SSSSSS     ",
	},
	{
		"    BB    BB    ",
		"    HB    BH    ",
		"    HB    BH    ",
		"   BBBBBBBBBB   ",
		"  BBBHHHBBBBBB  ",
		"  BBBBBBBBBBBB  ",
		" MSBBBBBBBBBBSM ",
		" MSBBBBBBBBBBSM ",
		" MSBBBBBBBBBBSM ",
		" SSBBBBBBBBBBSS ",
		"   BBBBBBBBBB   ",
		"    SSSSSSSS    ",
		"     SSSSSS     ",
	},
	{
		"      BBSS      ",
		"     BBBSSB     ",
		"     BBBBBSS    ",
		"    BBBBBBBB    ",
		"   BBHHHBBBBB   ",
		" BBSBBBBBBBBSBB ",
		" BBSBBBBBBBBSBB ",
		" SSSBBBBBBBBSSS ",
		" BBBBBBBBBBBBBB ",
		"  BBBBBBBBBBBB  ",
		"  BBBBBBBBBBBB  ",
		"   SSSSSSSSSS   ",
		"     SSSSSS     ",
	},
}

var robotFaces = [...][5]string{
	{
		"    MMMMMMMM    ",
		"   MMWWMMWWMM   ",
		"   MMWWMMWWMM   ",
		"   MMWWMMWWMM   ",
		"    MMMMMMMM    ",
	},
	{
		"    MMMMMMMM    ",
		"  MMWWMMMMWWMM  ",
		"  MMWWMMMMWWMM  ",
		"  MMMMMYYMMMMM  ",
		"    MMMMMMMM    ",
	},
	{
		"    MMMMMMMM    ",
		"   MMWMMMMWMM   ",
		"  MMWMWMMWMWMM  ",
		"  MMMMMMMMMMMM  ",
		"   MMMMMMMMMM   ",
	},
	{
		"    MMWWWWMM    ",
		"   MMMWHMWMMM   ",
		"   MMMWMMWMMM   ",
		"   MMMWWWWMMM   ",
		"    MMMMMMMM    ",
	},
	{
		"    MMMMMMMM    ",
		"  MMWWMMMMMMMM  ",
		"  MMWWMMMWWWMM  ",
		"  MHHMMMMMMHHM  ",
		"    MMMMMMMM    ",
	},
	{
		"    MMMMMMMM    ",
		"   MWWMMMMWWM   ",
		"  MMWWMMMMWWMM  ",
		"  MMWWMRRMWWMM  ",
		"   MMMMRRMMMM   ",
	},
}

var robotBodies = [...][3]string{
	{
		"    BHHHHHHB    ",
		"   BBBBYYBBBB   ",
		"  SSSBBYYBBSSS  ",
	},
	{
		"    MMMMMMMM    ",
		"   BBBWYYWBBB   ",
		"  SSSBWWWWBSSS  ",
	},
	{
		"    SSBBBBSS    ",
		"   BSSHHHHSSB   ",
		"  SSSSBBBBSSSS  ",
	},
}

var robotPalettes = [...][8]uint32{
	{0xc8dcfc, 0x407ff5, 0x3762bf, 0x24244c, 0x93bafa, 0xeab308, 0xffffff, 0x6366f1},
	{0xfdd8be, 0xf86d1c, 0xc1531c, 0x4b1b1c, 0xfcb27f, 0xeab308, 0xffffff, 0xef4444},
	{0xbdebe6, 0x19b2b0, 0x198791, 0x182c4e, 0x7ed8ce, 0x22c55e, 0xffffff, 0x3b82f6},
	{0xe7cffd, 0xa057f6, 0x7847c0, 0x24244c, 0xcfa2fb, 0xec4899, 0xffffff, 0x6366f1},
	{0xfacce2, 0xec488f, 0xb83a6a, 0x4b1b1c, 0xf59ac7, 0xf97316, 0xffffff, 0xef4444},
	{0xf9eaba, 0xecab0a, 0xb9810c, 0x4e280f, 0xf3d577, 0xef4444, 0xffffff, 0xf97316},
}

func renderRobot(seed int) []byte {
	// Scale the grid with hard edges before the browser downsamples it at the
	// display size. Palette index zero fills the entire background.
	const scale = 8
	colors := robotPalettes[seed%len(robotPalettes)]
	palette := make(color.Palette, len(colors))
	for i, rgb := range colors {
		palette[i] = color.RGBA{R: byte(rgb >> 16), G: byte(rgb >> 8), B: byte(rgb), A: 255}
	}
	img := image.NewPaletted(image.Rect(0, 0, 16*scale, 16*scale), palette)
	paint := func(top int, rows []string) {
		for y, row := range rows {
			for x := range len(row) {
				if row[x] == ' ' {
					continue
				}
				index := strings.IndexByte(robotColors, row[x])
				cell := image.Rect(x*scale, (top+y)*scale, (x+1)*scale, (top+y+1)*scale)
				draw.Draw(img, cell, image.NewUniform(palette[index]), image.Point{}, draw.Src)
			}
		}
	}
	paint(13, robotBodies[seed/(robotPairs*len(robotFaces))][:])
	paint(1, robotHeads[seed/len(robotPalettes)%len(robotHeads)][:])
	paint(7, robotFaces[seed/robotPairs%len(robotFaces)][:])
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}
