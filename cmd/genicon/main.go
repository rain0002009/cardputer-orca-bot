package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// Generates a 256x256 square full-bleed PNG icon (no rounded corners, no outer border)
// per CardputerZero CP0_dev.md store icon guidelines.
func main() {
	outPath := flag.String("out", "assets/icon.png", "output PNG path")
	flag.Parse()

	const size = 256
	img := image.NewRGBA(image.Rect(0, 0, size, size))

	// 1. Deep ocean diagonal gradient background (full-bleed square, no border/rounding)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			t := (float64(x)*0.45 + float64(y)*0.55) / float64(size)
			r := lerp(10, 17, t)
			g := lerp(24, 46, t)
			b := lerp(48, 86, t)

			// Subtle radial cyan glow near center
			dx := float64(x) - 128
			dy := float64(y) - 118
			dist := math.Sqrt(dx*dx + dy*dy)
			if dist < 130 {
				glow := math.Pow(1.0-dist/130.0, 2.0)
				r = clampByte(float64(r) + 12*glow)
				g = clampByte(float64(g) + 52*glow)
				b = clampByte(float64(b) + 68*glow)
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}

	// 2. Stylized geometric Orca chat bubble + dorsal fin emblem (anti-aliased SDF)
	cyan := color.RGBA{R: 34, G: 211, B: 238, A: 255}
	teal := color.RGBA{R: 45, G: 212, B: 191, A: 255}
	white := color.RGBA{R: 241, G: 248, B: 255, A: 255}
	navy := color.RGBA{R: 12, G: 26, B: 48, A: 255}

	// Outer speech bubble body (rounded pill inside full-bleed canvas)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5

			// Main chat bubble: center (128, 120), half-size (78, 58), radius 34
			dBubble := sdRoundedBox(px-128, py-120, 78, 58, 34)
			// Speech tail triangle at bottom-left
			dTail := sdTriangle(px, py, 74, 166, 108, 168, 62, 206)
			dShape := math.Min(dBubble, dTail)

			if dShape < 1.5 {
				alpha := smoothCover(dShape)
				t := clamp01((px - 50) / 156.0)
				col := blendColor(cyan, teal, t)
				blendPixel(img, x, y, col, alpha)
			}

			// Inner dark cutout (leaving bold glowing chat ring)
			dInner := sdRoundedBox(px-128, py-120, 62, 42, 22)
			if dInner < 1.5 {
				blendPixel(img, x, y, navy, smoothCover(dInner))
			}

			// Stylized Orca dorsal fin + wave crest inside left of bubble
			dFin := sdOrcaFin(px, py)
			if dFin < 1.5 {
				blendPixel(img, x, y, white, smoothCover(dFin))
			}

			// Three clean signal/chat dots on the right side inside bubble
			for i, cx := range []float64{136, 156, 176} {
				dDot := math.Hypot(px-cx, py-130) - 6.5
				if dDot < 1.5 {
					dotCol := cyan
					if i == 1 {
						dotCol = white
					} else if i == 2 {
						dotCol = teal
					}
					blendPixel(img, x, y, dotCol, smoothCover(dDot))
				}
			}

			// Subtle Orca eye patch mark near fin base
			dEye := sdEllipse(px-102, py-127, 10.5, 5.5, -0.32)
			if dEye < 1.5 {
				blendPixel(img, x, y, cyan, smoothCover(dEye))
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir failed: %v\n", err)
		os.Exit(1)
	}
	f, err := os.Create(*outPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create icon failed: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		fmt.Fprintf(os.Stderr, "encode png failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Generated 256x256 icon at %s\n", *outPath)
}

func sdOrcaFin(px, py float64) float64 {
	// Sleek swept Orca dorsal fin: single clean curved silhouette carved by subtracting a trailing arc.
	dBlade := sdTriangle(px, py, 78, 144, 118, 84, 121, 144)
	dBase := sdRoundedBox(px-99, py-141, 22, 6, 5)
	dCarve := -(math.Hypot(px-138, py-118) - 24.0)
	dFin := math.Max(dBlade, dCarve)
	return math.Min(dFin, dBase)
}

func sdRoundedBox(px, py, bx, by, r float64) float64 {
	qx := math.Abs(px) - bx + r
	qy := math.Abs(py) - by + r
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	in := math.Min(math.Max(qx, qy), 0)
	return out + in - r
}

func sdEllipse(px, py, rx, ry, angle float64) float64 {
	ca, sa := math.Cos(angle), math.Sin(angle)
	x := px*ca - py*sa
	y := px*sa + py*ca
	k := math.Hypot(x/rx, y/ry)
	return (k - 1.0) * math.Min(rx, ry)
}

func sdTriangle(px, py, ax, ay, bx, by, cx, cy float64) float64 {
	e0x, e0y := bx-ax, by-ay
	e1x, e1y := cx-bx, cy-by
	e2x, e2y := ax-cx, ay-cy

	v0x, v0y := px-ax, py-ay
	v1x, v1y := px-bx, py-by
	v2x, v2y := px-cx, py-cy

	pq0x, pq0y := v0x-e0x*clamp01((v0x*e0x+v0y*e0y)/(e0x*e0x+e0y*e0y)), v0y-e0y*clamp01((v0x*e0x+v0y*e0y)/(e0x*e0x+e0y*e0y))
	pq1x, pq1y := v1x-e1x*clamp01((v1x*e1x+v1y*e1y)/(e1x*e1x+e1y*e1y)), v1y-e1y*clamp01((v1x*e1x+v1y*e1y)/(e1x*e1x+e1y*e1y))
	pq2x, pq2y := v2x-e2x*clamp01((v2x*e2x+v2y*e2y)/(e2x*e2x+e2y*e2y)), v2y-e2y*clamp01((v2x*e2x+v2y*e2y)/(e2x*e2x+e2y*e2y))

	s := math.Copysign(1.0, e0x*e2y-e0y*e2x)
	d0 := pq0x*pq0x + pq0y*pq0y
	d1 := pq1x*pq1x + pq1y*pq1y
	d2 := pq2x*pq2x + pq2y*pq2y
	dMin := math.Min(d0, math.Min(d1, d2))

	c0 := s * (v0x*e0y - v0y*e0x)
	c1 := s * (v1x*e1y - v1y*e1x)
	c2 := s * (v2x*e2y - v2y*e2x)
	cMin := math.Min(c0, math.Min(c1, c2))

	dist := math.Sqrt(dMin)
	if cMin > 0 {
		return -dist
	}
	return dist
}

func smoothCover(d float64) float64 {
	return clamp01(0.5 - d*0.7)
}

func blendPixel(img *image.RGBA, x, y int, src color.RGBA, alpha float64) {
	if alpha <= 0 {
		return
	}
	dst := img.RGBAAt(x, y)
	inv := 1.0 - alpha
	img.SetRGBA(x, y, color.RGBA{
		R: clampByte(float64(src.R)*alpha + float64(dst.R)*inv),
		G: clampByte(float64(src.G)*alpha + float64(dst.G)*inv),
		B: clampByte(float64(src.B)*alpha + float64(dst.B)*inv),
		A: 255,
	})
}

func blendColor(a, b color.RGBA, t float64) color.RGBA {
	return color.RGBA{
		R: lerp(a.R, b.R, t),
		G: lerp(a.G, b.G, t),
		B: lerp(a.B, b.B, t),
		A: 255,
	}
}

func lerp(a, b uint8, t float64) uint8 {
	t = clamp01(t)
	return clampByte(float64(a)*(1-t) + float64(b)*t)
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

func clampByte(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(math.Round(v))
}
