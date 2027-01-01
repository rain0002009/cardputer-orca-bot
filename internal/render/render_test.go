package render

import (
	"image/color"
	"testing"
)

func TestCanvasDimensionsAndRGB565(t *testing.T) {
	c := NewCanvas()
	if c.Bounds().Dx() != 320 || c.Bounds().Dy() != 170 {
		t.Fatalf("unexpected canvas bounds: %v", c.Bounds())
	}

	// Pure red -> RGB565 0xF800
	if got := RGB565(255, 0, 0); got != 0xF800 {
		t.Fatalf("RGB565 red = 0x%04X, want 0xF800", got)
	}
	// Pure green -> RGB565 0x07E0
	if got := RGB565(0, 255, 0); got != 0x07E0 {
		t.Fatalf("RGB565 green = 0x%04X, want 0x07E0", got)
	}
	// Pure blue -> RGB565 0x001F
	if got := RGB565(0, 0, 255); got != 0x001F {
		t.Fatalf("RGB565 blue = 0x%04X, want 0x001F", got)
	}

	c.Clear(color.RGBA{R: 0, G: 255, B: 0, A: 255})
	fb := make([]byte, 320*170*2)
	c.WriteRGB565(fb, 320, 170, 640)
	// Little endian 0x07E0 -> 0xE0, 0x07
	if fb[0] != 0xE0 || fb[1] != 0x07 {
		t.Fatalf("fb[0..1] = %02X %02X, want E0 07", fb[0], fb[1])
	}
}

func TestFontWrapCJKAndLatinWithinWidth(t *testing.T) {
	f := LoadFont("", 12)
	defer f.Close()

	maxW := 160
	sample := "CardputerZero 320x170 连接远程 Orca Bots 测试：支持中英文混排自动折行与长链接 orca://pair?code=1234567890abcdef1234567890\n第二段继续测试。"
	lines := f.WrapText(sample, maxW)
	if len(lines) < 3 {
		t.Fatalf("expected >= 3 wrapped lines, got %d: %q", len(lines), lines)
	}
	for i, line := range lines {
		w := f.MeasureWidth(line)
		if w > maxW+f.Size() {
			t.Errorf("line %d (%q) width=%d exceeds maxW=%d", i, line, w, maxW)
		}
	}

	// Render text to canvas and verify non-background pixels were drawn.
	c := NewCanvas()
	bg := color.RGBA{R: 12, G: 18, B: 28, A: 255}
	fg := color.RGBA{R: 240, G: 248, B: 255, A: 255}
	c.Clear(bg)
	f.DrawText(c, c.Bounds(), 8, 8, "Orca Bots 你好世界", fg)

	nonBg := 0
	for y := 0; y < 32; y++ {
		for x := 0; x < 200; x++ {
			off := c.Img.PixOffset(x, y)
			if c.Img.Pix[off] != bg.R || c.Img.Pix[off+1] != bg.G || c.Img.Pix[off+2] != bg.B {
				nonBg++
			}
		}
	}
	if nonBg == 0 {
		t.Fatal("expected rendered text pixels on canvas, found none")
	}
}

func TestTruncateFitsMaxWidth(t *testing.T) {
	f := LoadFont("", 12)
	defer f.Close()
	out := f.Truncate("这是一个非常长的测试标题用于验证像素级截断功能", 80)
	if w := f.MeasureWidth(out); w > 80 {
		t.Fatalf("truncated string %q width %d > 80", out, w)
	}
}

func TestCanvasBlitRGBAAndClipping(t *testing.T) {
	c := NewCanvas()
	bg := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	c.Clear(bg)

	// Build a 4x3 RGBA pattern where each pixel encodes (x, y).
	srcW, srcH := 4, 3
	src := make([]byte, srcW*srcH*4)
	for y := 0; y < srcH; y++ {
		for x := 0; x < srcW; x++ {
			off := (y*srcW + x) * 4
			src[off] = uint8(100 + x*10)
			src[off+1] = uint8(50 + y*20)
			src[off+2] = 200
			src[off+3] = 255
		}
	}

	// 1. In-bounds blit at (10, 20)
	c.BlitRGBA(10, 20, srcW, srcH, src)
	for y := 0; y < srcH; y++ {
		for x := 0; x < srcW; x++ {
			got := c.Img.RGBAAt(10+x, 20+y)
			want := color.RGBA{R: uint8(100 + x*10), G: uint8(50 + y*20), B: 200, A: 255}
			if got != want {
				t.Fatalf("pixel (%d,%d) = %+v, want %+v", 10+x, 20+y, got, want)
			}
		}
	}
	if got := c.Img.RGBAAt(9, 20); got != bg {
		t.Fatalf("adjacent pixel (9,20) overwritten: got %+v, want %+v", got, bg)
	}

	// 2. Top-left negative clipping at (-2, -1): only src[2..3, 1..2] should appear at (0..1, 0..1)
	c.Clear(bg)
	c.BlitRGBA(-2, -1, srcW, srcH, src)
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			got := c.Img.RGBAAt(x, y)
			want := color.RGBA{R: uint8(100 + (x+2)*10), G: uint8(50 + (y+1)*20), B: 200, A: 255}
			if got != want {
				t.Fatalf("top-left clipped pixel (%d,%d) = %+v, want %+v", x, y, got, want)
			}
		}
	}
	if got := c.Img.RGBAAt(2, 0); got != bg {
		t.Fatalf("pixel outside top-left clip (2,0) = %+v, want %+v", got, bg)
	}

	// 3. Bottom-right overflow clipping at (318, 168): only src[0..1, 0..1] should appear
	c.Clear(bg)
	c.BlitRGBA(ScreenWidth-2, ScreenHeight-2, srcW, srcH, src)
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			got := c.Img.RGBAAt(ScreenWidth-2+x, ScreenHeight-2+y)
			want := color.RGBA{R: uint8(100 + x*10), G: uint8(50 + y*20), B: 200, A: 255}
			if got != want {
				t.Fatalf("bottom-right clipped pixel (%d,%d) = %+v, want %+v", ScreenWidth-2+x, ScreenHeight-2+y, got, want)
			}
		}
	}

	// 4. Out-of-bounds, invalid sizes, and short buffers must be safe no-ops
	c.Clear(bg)
	c.BlitRGBA(-10, -10, srcW, srcH, src)
	c.BlitRGBA(ScreenWidth, ScreenHeight, srcW, srcH, src)
	c.BlitRGBA(0, 0, 0, 10, src)
	c.BlitRGBA(0, 0, 10, -1, src)
	c.BlitRGBA(0, 0, 10, 10, src[:8])
	if got := c.Img.RGBAAt(0, 0); got != bg {
		t.Fatalf("no-op BlitRGBA modified canvas pixel (0,0): got %+v, want %+v", got, bg)
	}
}
