package render

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

const (
	ScreenWidth  = 320
	ScreenHeight = 170
)

// Canvas is a strict 320x170 software framebuffer shared across Linux fbdev,
// Windows Win32 preview, and PNG screenshot export.
type Canvas struct {
	Img *image.RGBA
}

// NewCanvas allocates a 320x170 RGBA canvas.
func NewCanvas() *Canvas {
	return &Canvas{
		Img: image.NewRGBA(image.Rect(0, 0, ScreenWidth, ScreenHeight)),
	}
}

func (c *Canvas) Bounds() image.Rectangle {
	return c.Img.Bounds()
}

// Clear fills the entire 320x170 frame with col.
func (c *Canvas) Clear(col color.RGBA) {
	pix := c.Img.Pix
	for i := 0; i < len(pix); i += 4 {
		pix[i] = col.R
		pix[i+1] = col.G
		pix[i+2] = col.B
		pix[i+3] = col.A
	}
}

// SetPixel sets (x, y) with alpha blending when col.A < 255.
func (c *Canvas) SetPixel(x, y int, col color.RGBA) {
	if x < 0 || y < 0 || x >= ScreenWidth || y >= ScreenHeight {
		return
	}
	off := c.Img.PixOffset(x, y)
	if col.A == 255 {
		c.Img.Pix[off] = col.R
		c.Img.Pix[off+1] = col.G
		c.Img.Pix[off+2] = col.B
		c.Img.Pix[off+3] = 255
		return
	}
	if col.A == 0 {
		return
	}
	a := uint32(col.A)
	inv := 255 - a
	c.Img.Pix[off] = uint8((uint32(col.R)*a + uint32(c.Img.Pix[off])*inv) / 255)
	c.Img.Pix[off+1] = uint8((uint32(col.G)*a + uint32(c.Img.Pix[off+1])*inv) / 255)
	c.Img.Pix[off+2] = uint8((uint32(col.B)*a + uint32(c.Img.Pix[off+2])*inv) / 255)
	c.Img.Pix[off+3] = 255
}

// FillRect fills [x, x+w) x [y, y+h) clipped to the canvas.
func (c *Canvas) FillRect(x, y, w, h int, col color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	x0, y0 := maxInt(x, 0), maxInt(y, 0)
	x1, y1 := minInt(x+w, ScreenWidth), minInt(y+h, ScreenHeight)
	for yy := y0; yy < y1; yy++ {
		if col.A == 255 {
			row := c.Img.PixOffset(x0, yy)
			for xx := x0; xx < x1; xx++ {
				c.Img.Pix[row] = col.R
				c.Img.Pix[row+1] = col.G
				c.Img.Pix[row+2] = col.B
				c.Img.Pix[row+3] = 255
				row += 4
			}
		} else {
			for xx := x0; xx < x1; xx++ {
				c.SetPixel(xx, yy, col)
			}
		}
	}
}

// BlitRGBA copies a tightly packed srcW x srcH RGBA image onto the canvas at
// (dstX, dstY), clipping safely to the 320x170 framebuffer bounds with fast
// row copies and zero per-pixel allocations.
func (c *Canvas) BlitRGBA(dstX, dstY, srcW, srcH int, rgba []byte) {
	if srcW <= 0 || srcH <= 0 || len(rgba) < srcW*srcH*4 {
		return
	}
	x0 := maxInt(dstX, 0)
	y0 := maxInt(dstY, 0)
	x1 := minInt(dstX+srcW, ScreenWidth)
	y1 := minInt(dstY+srcH, ScreenHeight)
	if x0 >= x1 || y0 >= y1 {
		return
	}

	copyBytes := (x1 - x0) * 4
	srcStartX := (x0 - dstX) * 4
	srcStride := srcW * 4
	for y := y0; y < y1; y++ {
		srcOff := (y-dstY)*srcStride + srcStartX
		dstOff := c.Img.PixOffset(x0, y)
		copy(c.Img.Pix[dstOff:dstOff+copyBytes], rgba[srcOff:srcOff+copyBytes])
	}
}

// FillRoundedRect fills a rectangle with small crisp corners (radius 1..4).
func (c *Canvas) FillRoundedRect(x, y, w, h, r int, col color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	if r <= 0 || w < 4 || h < 4 {
		c.FillRect(x, y, w, h, col)
		return
	}
	if r > 3 {
		r = 3
	}
	for yy := 0; yy < h; yy++ {
		inset := 0
		distY := yy
		if h-1-yy < distY {
			distY = h - 1 - yy
		}
		if r == 1 {
			if distY == 0 {
				inset = 1
			}
		} else if r == 2 {
			if distY == 0 {
				inset = 2
			} else if distY == 1 {
				inset = 1
			}
		} else if r >= 3 {
			if distY == 0 {
				inset = 2
			} else if distY == 1 {
				inset = 1
			}
		}
		c.FillRect(x+inset, y+yy, w-inset*2, 1, col)
	}
}

// DrawRect draws a 1px outline around [x, x+w) x [y, y+h).
func (c *Canvas) DrawRect(x, y, w, h int, col color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	c.FillRect(x, y, w, 1, col)
	c.FillRect(x, y+h-1, w, 1, col)
	c.FillRect(x, y, 1, h, col)
	c.FillRect(x+w-1, y, 1, h, col)
}

// HLine draws a 1px horizontal line.
func (c *Canvas) HLine(x, y, w int, col color.RGBA) {
	c.FillRect(x, y, w, 1, col)
}

// VLine draws a 1px vertical line.
func (c *Canvas) VLine(x, y, h int, col color.RGBA) {
	c.FillRect(x, y, 1, h, col)
}

// DrawScrollbar renders a compact vertical scrollbar track and thumb.
func (c *Canvas) DrawScrollbar(x, y, h, total, visible, offset int, trackCol, thumbCol color.RGBA) {
	if total <= visible || h <= 4 || visible <= 0 {
		return
	}
	c.FillRect(x, y, 3, h, trackCol)
	thumbH := (h * visible) / total
	if thumbH < 10 {
		thumbH = 10
	}
	if thumbH > h {
		thumbH = h
	}
	maxOff := total - visible
	if offset < 0 {
		offset = 0
	}
	if offset > maxOff {
		offset = maxOff
	}
	thumbY := y
	if maxOff > 0 {
		thumbY = y + ((h - thumbH) * offset) / maxOff
	}
	c.FillRect(x, thumbY, 3, thumbH, thumbCol)
}

// RGB565 converts 8-bit RGB to CardputerZero's little-endian 16-bit RGB565 pixel.
func RGB565(r, g, b uint8) uint16 {
	return (uint16(r>>3) << 11) | (uint16(g>>2) << 5) | uint16(b>>3)
}

// WriteRGB565 writes the 320x170 canvas into a framebuffer byte slice with the
// given row stride (lineLength, typically 640 bytes on CardputerZero).
func (c *Canvas) WriteRGB565(dst []byte, fbWidth, fbHeight, lineLength int) {
	w := minInt(ScreenWidth, fbWidth)
	h := minInt(ScreenHeight, fbHeight)
	for y := 0; y < h; y++ {
		srcRow := y * c.Img.Stride
		dstRow := y * lineLength
		if dstRow+w*2 > len(dst) {
			break
		}
		for x := 0; x < w; x++ {
			so := srcRow + x*4
			px := RGB565(c.Img.Pix[so], c.Img.Pix[so+1], c.Img.Pix[so+2])
			do := dstRow + x*2
			dst[do] = byte(px & 0xFF)
			dst[do+1] = byte(px >> 8)
		}
	}
}

// WriteBGRA writes the 320x170 canvas as 32-bit BGRA (used by Win32 StretchDIBits
// and 32bpp Linux framebuffers).
func (c *Canvas) WriteBGRA(dst []byte, fbWidth, fbHeight, lineLength int) {
	w := minInt(ScreenWidth, fbWidth)
	h := minInt(ScreenHeight, fbHeight)
	for y := 0; y < h; y++ {
		srcRow := y * c.Img.Stride
		dstRow := y * lineLength
		if dstRow+w*4 > len(dst) {
			break
		}
		for x := 0; x < w; x++ {
			so := srcRow + x*4
			do := dstRow + x*4
			dst[do] = c.Img.Pix[so+2]   // B
			dst[do+1] = c.Img.Pix[so+1] // G
			dst[do+2] = c.Img.Pix[so]   // R
			dst[do+3] = 255             // A
		}
	}
}

// SavePNG writes the canvas as a PNG image.
func (c *Canvas) SavePNG(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, c.Img)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
