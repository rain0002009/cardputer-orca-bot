package render

import (
	"image"
	"image/color"
	"image/draw"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// FontRenderer wraps a primary CJK-capable font face and an optional fallback face,
// providing accurate pixel measurement, CJK/Latin word wrapping, and clipped drawing.
type FontRenderer struct {
	primary    font.Face
	fallback   font.Face
	size       int
	ascent     int
	lineHeight int
	sourcePath string
}

// LoadFont loads a TrueType/OpenType/TTC font following CP0_dev.md recommendations:
// >= 12px Regular weight, prioritizing Noto CJK Sans on Linux and Microsoft YaHei /
// Noto Sans SC / SimHei on Windows, with a built-in bitmap fallback so startup never fails.
func LoadFont(preferredPath string, size int) *FontRenderer {
	if size < 12 {
		size = 12
	}

	candidates := candidateFontPaths(preferredPath)
	var loaded []font.Face
	var loadedPath string

	for _, p := range candidates {
		if p == "" {
			continue
		}
		face, err := openFontFace(p, float64(size))
		if err != nil {
			continue
		}
		if loadedPath == "" {
			loadedPath = p
		}
		loaded = append(loaded, face)
		if len(loaded) >= 2 {
			break
		}
	}

	var primary, fallback font.Face
	switch len(loaded) {
	case 0:
		primary = basicfont.Face7x13
		loadedPath = "builtin:basicfont-7x13"
	case 1:
		primary = loaded[0]
		fallback = basicfont.Face7x13
	default:
		primary = loaded[0]
		fallback = loaded[1]
	}

	m := primary.Metrics()
	ascent := m.Ascent.Ceil()
	descent := m.Descent.Ceil()
	lineH := ascent + descent + 2
	if lineH < size+2 {
		lineH = size + 2
	}

	return &FontRenderer{
		primary:    primary,
		fallback:   fallback,
		size:       size,
		ascent:     ascent,
		lineHeight: lineH,
		sourcePath: loadedPath,
	}
}

// NewBuiltinFont creates a FontRenderer using only the embedded bitmap face.
func NewBuiltinFont() *FontRenderer {
	m := basicfont.Face7x13.Metrics()
	return &FontRenderer{
		primary:    basicfont.Face7x13,
		size:       12,
		ascent:     m.Ascent.Ceil(),
		lineHeight: m.Height.Ceil() + 1,
		sourcePath: "builtin:basicfont-7x13",
	}
}

func (f *FontRenderer) Close() error {
	if f.primary != nil && f.primary != basicfont.Face7x13 {
		_ = f.primary.Close()
	}
	if f.fallback != nil && f.fallback != basicfont.Face7x13 {
		_ = f.fallback.Close()
	}
	return nil
}

func (f *FontRenderer) LineHeight() int {
	return f.lineHeight
}

func (f *FontRenderer) Size() int {
	return f.size
}

func (f *FontRenderer) SourcePath() string {
	return f.sourcePath
}

func (f *FontRenderer) faceForRune(r rune) font.Face {
	if f.primary != nil {
		if _, ok := f.primary.GlyphAdvance(r); ok {
			return f.primary
		}
	}
	if f.fallback != nil {
		if _, ok := f.fallback.GlyphAdvance(r); ok {
			return f.fallback
		}
	}
	return f.primary
}

// RuneWidth returns the horizontal pixel advance of a single rune.
func (f *FontRenderer) RuneWidth(r rune) int {
	face := f.faceForRune(r)
	if face == nil {
		return 7
	}
	adv, ok := face.GlyphAdvance(r)
	if !ok {
		return f.size / 2
	}
	w := adv.Round()
	if w <= 0 {
		return f.size / 2
	}
	return w
}

// MeasureWidth returns the total pixel width of s.
func (f *FontRenderer) MeasureWidth(s string) int {
	var total fixed.Int26_6
	for _, r := range s {
		face := f.faceForRune(r)
		if face == nil {
			total += fixed.I(7)
			continue
		}
		adv, ok := face.GlyphAdvance(r)
		if !ok {
			total += fixed.I(f.size / 2)
			continue
		}
		total += adv
	}
	return total.Ceil()
}

// Truncate clips s to fit inside maxWidth pixels, appending "..." if shortened.
func (f *FontRenderer) Truncate(s string, maxWidth int) string {
	if maxWidth <= 0 || s == "" {
		return ""
	}
	if f.MeasureWidth(s) <= maxWidth {
		return s
	}
	ellipsis := "..."
	ellW := f.MeasureWidth(ellipsis)
	if ellW >= maxWidth {
		return ""
	}
	limit := maxWidth - ellW
	var b strings.Builder
	width := 0
	for _, r := range s {
		rw := f.RuneWidth(r)
		if width+rw > limit {
			break
		}
		b.WriteRune(r)
		width += rw
	}
	b.WriteString(ellipsis)
	return b.String()
}

// WrapText splits text into visual lines whose rendered widths do not exceed maxWidth.
// It handles newlines, CJK rune-level breaks, Latin word boundaries, and long URLs/tokens.
func (f *FontRenderer) WrapText(text string, maxWidth int) []string {
	if maxWidth < 12 {
		maxWidth = 12
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	paragraphs := strings.Split(text, "\n")

	var lines []string
	for _, para := range paragraphs {
		if para == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, f.wrapParagraph(para, maxWidth)...)
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func (f *FontRenderer) wrapParagraph(para string, maxWidth int) []string {
	runes := []rune(para)
	var lines []string
	var cur []rune
	curW := 0

	i := 0
	for i < len(runes) {
		r := runes[i]

		// CJK / full-width / punctuation can wrap cleanly per rune.
		if isBreakableRune(r) {
			rw := f.RuneWidth(r)
			if curW > 0 && curW+rw > maxWidth {
				lines = append(lines, strings.TrimRight(string(cur), " "))
				cur = cur[:0]
				curW = 0
			}
			cur = append(cur, r)
			curW += rw
			i++
			continue
		}

		// Whitespace: collapse leading spaces on wrapped lines.
		if unicode.IsSpace(r) {
			rw := f.RuneWidth(' ')
			if curW == 0 {
				i++
				continue
			}
			if curW+rw > maxWidth {
				lines = append(lines, strings.TrimRight(string(cur), " "))
				cur = cur[:0]
				curW = 0
				i++
				continue
			}
			cur = append(cur, ' ')
			curW += rw
			i++
			continue
		}

		// Collect contiguous Latin / ASCII word token.
		start := i
		for i < len(runes) && !unicode.IsSpace(runes[i]) && !isBreakableRune(runes[i]) {
			i++
		}
		word := runes[start:i]
		wordStr := string(word)
		wordW := f.MeasureWidth(wordStr)

		if curW+wordW <= maxWidth {
			cur = append(cur, word...)
			curW += wordW
			continue
		}

		// Word fits on a fresh line -> flush current line first.
		if curW > 0 && wordW <= maxWidth {
			lines = append(lines, strings.TrimRight(string(cur), " "))
			cur = append(cur[:0], word...)
			curW = wordW
			continue
		}

		// Word is wider than maxWidth (e.g. pairing URL or long ID) -> break by rune.
		for _, wr := range word {
			rw := f.RuneWidth(wr)
			if curW > 0 && curW+rw > maxWidth {
				lines = append(lines, strings.TrimRight(string(cur), " "))
				cur = cur[:0]
				curW = 0
			}
			cur = append(cur, wr)
			curW += rw
		}
	}

	if len(cur) > 0 {
		lines = append(lines, strings.TrimRight(string(cur), " "))
	}
	return lines
}

func isBreakableRune(r rune) bool {
	if r >= 0x2E80 && r <= 0x9FFF { // CJK radicals, punctuation, ideographs
		return true
	}
	if r >= 0xAC00 && r <= 0xD7AF { // Hangul
		return true
	}
	if r >= 0xF900 && r <= 0xFAFF { // CJK Compatibility Ideographs
		return true
	}
	if r >= 0xFF00 && r <= 0xFFEF { // Fullwidth forms
		return true
	}
	return false
}

// DrawText renders text at top-left (x, y) clipped to clipRect.
func (f *FontRenderer) DrawText(canvas *Canvas, clip image.Rectangle, x, y int, text string, col color.RGBA) {
	if text == "" || clip.Empty() {
		return
	}
	clip = clip.Intersect(canvas.Bounds())
	if clip.Empty() {
		return
	}
	src := image.NewUniform(col)
	dot := fixed.Point26_6{
		X: fixed.I(x),
		Y: fixed.I(y + f.ascent),
	}

	for _, r := range text {
		face := f.faceForRune(r)
		if face == nil {
			continue
		}
		dr, mask, maskp, adv, ok := face.Glyph(dot, r)
		if !ok {
			dot.X += fixed.I(f.size / 2)
			continue
		}
		clipped := dr.Intersect(clip)
		if !clipped.Empty() {
			mp := maskp.Add(clipped.Min.Sub(dr.Min))
			draw.DrawMask(canvas.Img, clipped, src, image.Point{}, mask, mp, draw.Over)
		}
		dot.X += adv
		if dot.X.Floor() >= clip.Max.X {
			break
		}
	}
}

func openFontFace(path string, size float64) (font.Face, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var parsed *sfnt.Font
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".ttc") || strings.HasSuffix(lower, ".otc") {
		col, err := opentype.ParseCollection(data)
		if err != nil {
			return nil, err
		}
		parsed, err = pickCollectionFont(col)
		if err != nil {
			return nil, err
		}
	} else {
		parsed, err = opentype.Parse(data)
		if err != nil {
			return nil, err
		}
	}

	return opentype.NewFace(parsed, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingFull,
	})
}

// pickCollectionFont selects the Simplified Chinese (SC) face in a Noto CJK TTC
// when present, otherwise index 0 (e.g., Microsoft YaHei Regular in msyh.ttc).
func pickCollectionFont(col *sfnt.Collection) (*sfnt.Font, error) {
	n := col.NumFonts()
	if n == 0 {
		return col.Font(0)
	}
	var buf sfnt.Buffer
	for i := 0; i < n; i++ {
		f, err := col.Font(i)
		if err != nil {
			continue
		}
		name, err := f.Name(&buf, sfnt.NameIDFull)
		if err == nil {
			u := strings.ToUpper(name)
			if strings.Contains(u, " SC") || strings.Contains(u, "HANS") || strings.Contains(u, "CJK SC") {
				return f, nil
			}
		}
	}
	return col.Font(0)
}

func candidateFontPaths(preferred string) []string {
	var list []string
	if strings.TrimSpace(preferred) != "" {
		list = append(list, preferred)
	}
	if envFont := strings.TrimSpace(os.Getenv("CARDPUTER_ORCA_FONT")); envFont != "" {
		list = append(list, envFont)
	}

	if runtime.GOOS == "windows" {
		winDir := os.Getenv("WINDIR")
		if winDir == "" {
			winDir = `C:\Windows`
		}
		fontsDir := filepath.Join(winDir, "Fonts")
		list = append(list,
			filepath.Join(fontsDir, "msyh.ttc"),
			filepath.Join(fontsDir, "NotoSansSC-VF.ttf"),
			filepath.Join(fontsDir, "simhei.ttf"),
			filepath.Join(fontsDir, "simsun.ttc"),
			filepath.Join(fontsDir, "segoeui.ttf"),
			filepath.Join(fontsDir, "arial.ttf"),
		)
		return list
	}

	// Linux / CardputerZero: prioritize Noto CJK Sans per CP0_dev.md, then DejaVu Sans & JetBrains Mono.
	list = append(list,
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/opentype/noto/NotoSansSC-Regular.otf",
		"/usr/share/fonts/truetype/noto/NotoSansSC-Regular.ttf",
		"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/truetype/jetbrains-mono/JetBrainsMono-Regular.ttf",
	)
	list = append(list, scanLinuxFontDir("/usr/share/fonts")...)
	return list
}

func scanLinuxFontDir(root string) []string {
	var notoCJK, other []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		lower := strings.ToLower(d.Name())
		if !strings.HasSuffix(lower, ".ttf") && !strings.HasSuffix(lower, ".otf") && !strings.HasSuffix(lower, ".ttc") {
			return nil
		}
		if strings.Contains(lower, "notosanscjk") || strings.Contains(lower, "notosanssc") {
			if strings.Contains(lower, "regular") || !strings.Contains(lower, "bold") {
				notoCJK = append(notoCJK, path)
			}
		} else if strings.Contains(lower, "dejavusans.ttf") || strings.Contains(lower, "jetbrainsmono-regular") {
			other = append(other, path)
		}
		return nil
	})
	return append(notoCJK, other...)
}
