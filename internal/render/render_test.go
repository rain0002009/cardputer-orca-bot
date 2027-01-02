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
