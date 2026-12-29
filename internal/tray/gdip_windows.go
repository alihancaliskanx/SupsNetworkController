//go:build windows

package tray

import (
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdiplus = windows.NewLazySystemDLL("gdiplus.dll")

	procGdiplusStartup         = gdiplus.NewProc("GdiplusStartup")
	procGdiplusShutdown        = gdiplus.NewProc("GdiplusShutdown")
	procGdipCreateFromHDC      = gdiplus.NewProc("GdipCreateFromHDC")
	procGdipDeleteGraphics     = gdiplus.NewProc("GdipDeleteGraphics")
	procGdipSetSmoothingMode   = gdiplus.NewProc("GdipSetSmoothingMode")
	procGdipCreateSolidFill    = gdiplus.NewProc("GdipCreateSolidFill")
	procGdipDeleteBrush        = gdiplus.NewProc("GdipDeleteBrush")
	procGdipCreatePen1         = gdiplus.NewProc("GdipCreatePen1")
	procGdipDeletePen          = gdiplus.NewProc("GdipDeletePen")
	procGdipCreatePath         = gdiplus.NewProc("GdipCreatePath")
	procGdipDeletePath         = gdiplus.NewProc("GdipDeletePath")
	procGdipAddPathArc         = gdiplus.NewProc("GdipAddPathArc")
	procGdipClosePathFigure    = gdiplus.NewProc("GdipClosePathFigure")
	procGdipFillPath           = gdiplus.NewProc("GdipFillPath")
	procGdipDrawPath           = gdiplus.NewProc("GdipDrawPath")
	procGdipFillEllipse        = gdiplus.NewProc("GdipFillEllipse")
)

const (
	smoothingModeAntiAlias = 4
	unitWorld              = 0
)

type gdiplusStartupInput struct {
	GdiplusVersion           uint32
	DebugEventCallback       uintptr
	SuppressBackgroundThread int32
	SuppressExternalCodecs   int32
}

func gdipStart() uintptr {
	var token uintptr
	in := gdiplusStartupInput{GdiplusVersion: 1}
	_, _, _ = procGdiplusStartup.Call(uintptr(unsafe.Pointer(&token)), uintptr(unsafe.Pointer(&in)), 0)
	return token
}

func gdipShutdown(token uintptr) {
	if token != 0 {
		_, _, _ = procGdiplusShutdown.Call(token)
	}
}

func f32(v float32) uintptr { return uintptr(math.Float32bits(v)) }

// argb converts a 0xRRGGBB hex value and alpha (0..255) into GDI+ ARGB.
func argb(rgb uint32, a uint8) uint32 {
	return uint32(a)<<24 | (rgb & 0x00FFFFFF)
}

type gdipCanvas struct {
	g uintptr
}

func newGdipCanvas(hdc windows.Handle) *gdipCanvas {
	var g uintptr
	_, _, _ = procGdipCreateFromHDC.Call(uintptr(hdc), uintptr(unsafe.Pointer(&g)))
	if g != 0 {
		_, _, _ = procGdipSetSmoothingMode.Call(g, smoothingModeAntiAlias)
	}
	return &gdipCanvas{g: g}
}

func (c *gdipCanvas) Close() {
	if c.g != 0 {
		_, _, _ = procGdipDeleteGraphics.Call(c.g)
		c.g = 0
	}
}

func (c *gdipCanvas) makeRoundPath(x, y, w, h, r float32) uintptr {
	var path uintptr
	_, _, _ = procGdipCreatePath.Call(0, uintptr(unsafe.Pointer(&path)))
	if path == 0 {
		return 0
	}
	d := r * 2
	if d > w {
		d = w
	}
	if d > h {
		d = h
	}
	_, _, _ = procGdipAddPathArc.Call(path, f32(x), f32(y), f32(d), f32(d), f32(180), f32(90))
	_, _, _ = procGdipAddPathArc.Call(path, f32(x+w-d), f32(y), f32(d), f32(d), f32(270), f32(90))
	_, _, _ = procGdipAddPathArc.Call(path, f32(x+w-d), f32(y+h-d), f32(d), f32(d), f32(0), f32(90))
	_, _, _ = procGdipAddPathArc.Call(path, f32(x), f32(y+h-d), f32(d), f32(d), f32(90), f32(90))
	_, _, _ = procGdipClosePathFigure.Call(path)
	return path
}

func (c *gdipCanvas) RoundRect(rc rect, radius float32, fillARGB, borderARGB uint32, borderW float32) {
	if c.g == 0 {
		return
	}
	x := float32(rc.left)
	y := float32(rc.top)
	w := float32(rc.right - rc.left)
	h := float32(rc.bottom - rc.top)
	if w <= 0 || h <= 0 {
		return
	}
	path := c.makeRoundPath(x, y, w, h, radius)
	if path == 0 {
		return
	}
	defer procGdipDeletePath.Call(path)

	if fillARGB>>24 > 0 {
		var br uintptr
		_, _, _ = procGdipCreateSolidFill.Call(uintptr(fillARGB), uintptr(unsafe.Pointer(&br)))
		if br != 0 {
			_, _, _ = procGdipFillPath.Call(c.g, br, path)
			_, _, _ = procGdipDeleteBrush.Call(br)
		}
	}
	if borderARGB>>24 > 0 && borderW > 0 {
		var pen uintptr
		_, _, _ = procGdipCreatePen1.Call(uintptr(borderARGB), f32(borderW), unitWorld, uintptr(unsafe.Pointer(&pen)))
		if pen != 0 {
			_, _, _ = procGdipDrawPath.Call(c.g, pen, path)
			_, _, _ = procGdipDeletePen.Call(pen)
		}
	}
}

func (c *gdipCanvas) Circle(x, y, d float32, fillARGB uint32) {
	if c.g == 0 || fillARGB>>24 == 0 {
		return
	}
	var br uintptr
	_, _, _ = procGdipCreateSolidFill.Call(uintptr(fillARGB), uintptr(unsafe.Pointer(&br)))
	if br != 0 {
		_, _, _ = procGdipFillEllipse.Call(c.g, br, f32(x), f32(y), f32(d), f32(d))
		_, _, _ = procGdipDeleteBrush.Call(br)
	}
}
