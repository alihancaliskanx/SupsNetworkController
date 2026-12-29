package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

type IconKind int

const (
	IconGray IconKind = iota
	IconGreen
	IconBlue
	IconAmber
)

func iconPalette(kind IconKind) (fill, ring color.RGBA) {
	switch kind {
	case IconGreen:
		return color.RGBA{0x22, 0xC5, 0x5E, 0xFF}, color.RGBA{0x14, 0x53, 0x2D, 0xFF}
	case IconBlue:
		return color.RGBA{0x3B, 0x82, 0xF6, 0xFF}, color.RGBA{0x1E, 0x3A, 0x8A, 0xFF}
	case IconAmber:
		return color.RGBA{0xF5, 0x9E, 0x0B, 0xFF}, color.RGBA{0x78, 0x35, 0x0F, 0xFF}
	default:
		return color.RGBA{0x6B, 0x72, 0x80, 0xFF}, color.RGBA{0x1F, 0x29, 0x37, 0xFF}
	}
}

// PNGBytes renders a 32x32 anti-aliased status badge as PNG bytes.
func PNGBytes(kind IconKind) []byte {
	const size = 32
	const center = 15.5
	const outerR = 14.0
	const innerR = 10.5
	const dotR = 3.8

	fill, ring := iconPalette(kind)
	white := color.RGBA{0xFF, 0xFF, 0xFF, 0xE6}

	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) - center
			dy := float64(y) - center
			d := math.Hypot(dx, dy)
			if d > outerR+0.8 {
				continue
			}
			var c color.RGBA
			switch {
			case d <= dotR:
				c = white
			case d <= innerR:
				c = fill
			default:
				c = ring
			}
			if d > outerR-0.8 {
				alpha := clamp01((outerR + 0.8 - d) / 1.6)
				c.A = uint8(float64(c.A) * alpha)
			}
			img.SetNRGBA(x, y, color.NRGBA(c))
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// ICOBytes wraps a 32x32 PNG icon in a standard Windows ICO container.
func ICOBytes(kind IconKind) []byte {
	pngData := PNGBytes(kind)
	var buf bytes.Buffer
	// ICONDIR: reserved(2), type=1(2), count=1(2)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	// ICONDIRENTRY: width, height, colorCount, reserved, planes, bitCount, bytesInRes, imageOffset
	buf.Write([]byte{32, 32, 0, 0})
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pngData)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(6+16))
	buf.Write(pngData)
	return buf.Bytes()
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
