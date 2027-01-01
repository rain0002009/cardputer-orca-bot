package ui

import "image/color"

// Palette tuned for high legibility on CardputerZero's 320x170 16-bit RGB565 LCD.
var (
	ColBg            = color.RGBA{R: 11, G: 18, B: 32, A: 255}    // #0B1220 deep ocean slate
	ColHeaderBg      = color.RGBA{R: 17, G: 28, B: 48, A: 255}    // #111C30
	ColFooterBg      = color.RGBA{R: 15, G: 24, B: 42, A: 255}    // #0F182A
	ColSubBarBg      = color.RGBA{R: 19, G: 31, B: 52, A: 255}    // #131F34
	ColCardBg        = color.RGBA{R: 22, G: 34, B: 54, A: 255}    // #162236
	ColCardSelected  = color.RGBA{R: 24, G: 52, B: 82, A: 255}    // #183452
	ColBorder        = color.RGBA{R: 36, G: 56, B: 86, A: 255}    // #243856
	ColFocusBorder   = color.RGBA{R: 56, G: 189, B: 248, A: 255}  // #38BDF8 sky cyan
	ColAccent        = color.RGBA{R: 34, G: 211, B: 238, A: 255}  // #22D3EE orca cyan
	ColTeal          = color.RGBA{R: 45, G: 212, B: 191, A: 255}  // #2DD4BF bot teal
	ColUserBubble    = color.RGBA{R: 20, G: 49, B: 78, A: 255}    // #14314E
	ColUserAccent    = color.RGBA{R: 56, G: 189, B: 248, A: 255}  // #38BDF8
	ColBotBubble     = color.RGBA{R: 22, G: 35, B: 56, A: 255}    // #162338
	ColBotAccent     = color.RGBA{R: 45, G: 212, B: 191, A: 255}  // #2DD4BF
	ColInputBg       = color.RGBA{R: 13, G: 21, B: 36, A: 255}    // #0D1524
	ColPillBg        = color.RGBA{R: 26, G: 46, B: 74, A: 255}    // #1A2E4A
	ColButtonBg      = color.RGBA{R: 14, G: 116, B: 144, A: 255}  // #0E7490
	ColButtonDim     = color.RGBA{R: 40, G: 55, B: 78, A: 255}    // #28374E
	ColText          = color.RGBA{R: 241, G: 245, B: 249, A: 255} // #F1F5F9
	ColTextMuted     = color.RGBA{R: 148, G: 163, B: 184, A: 255} // #94A3B8
	ColTextDim       = color.RGBA{R: 100, G: 116, B: 139, A: 255} // #64748B
	ColSuccess       = color.RGBA{R: 52, G: 211, B: 153, A: 255}  // #34D399
	ColWarn          = color.RGBA{R: 251, G: 191, B: 36, A: 255}  // #FBBF24
	ColError         = color.RGBA{R: 248, G: 113, B: 113, A: 255} // #F87171
	ColScrollTrack   = color.RGBA{R: 25, G: 38, B: 60, A: 255}
	ColScrollThumb   = color.RGBA{R: 71, G: 110, B: 150, A: 255}
)
