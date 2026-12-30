// Package flyout provides the platform-independent core for the native
// Spotify Encore Dark tray flyout: design tokens, motion engine, state model,
// keyboard navigation, and 400x548 logical layout geometry.
package flyout

import "math"

// Spotify Encore Dark palette in GDI+ ARGB (0xAARRGGBB) format.
const (
	ColorBgCanvas        uint32 = 0xFF121212
	ColorBgCard          uint32 = 0xFF181818
	ColorBgElevated      uint32 = 0xFF282828
	ColorBgElevatedHover uint32 = 0xFF333333
	ColorBgRowHover      uint32 = 0xFF222222
	ColorBgActiveTint    uint32 = 0xFF1A2E22
	ColorBgPendingTint   uint32 = 0xFF261E11
	ColorBgErrorTint     uint32 = 0xFF2A1719
	ColorBgUpdateTint    uint32 = 0xFF14261B
	ColorQuickOKTint     uint32 = 0xFF162D1F
	ColorQuickFailTint   uint32 = 0xFF2D1619
	ColorAdminRowTint    uint32 = 0x991A2E22

	ColorBorderSubtle  uint32 = 0xFF282828
	ColorBorderInner   uint32 = 0xFF242424
	ColorBorderControl uint32 = 0xFF6A6A6A
	ColorPendingBorder uint32 = 0x8CF59E0B
	ColorUpdateBorder  uint32 = 0x991DB954

	ColorTextPrimary   uint32 = 0xFFFFFFFF
	ColorTextSecondary uint32 = 0xFFB3B3B3
	ColorTextMuted     uint32 = 0xFF7A8288 // Only on ColorBgCanvas / ColorBgCard.
	ColorTextMutedElev uint32 = 0xFF8A9298 // Safe on ColorBgElevated / ColorBgActiveTint.
	ColorTextOnAccent  uint32 = 0xFF121212

	ColorBrandGreen      uint32 = 0xFF1DB954
	ColorBrandGreenHover uint32 = 0xFF1ED760
	ColorBrandGreenPress uint32 = 0xFF1AA64B
	ColorWarnAmber       uint32 = 0xFFF59E0B
	ColorWarnAmberHover  uint32 = 0xFFFBBF24
	ColorErrorRed        uint32 = 0xFFF15E6C

	ColorFocusRing        uint32 = 0xFF1ED760
	ColorFocusRingOnGreen uint32 = 0xFFFFFFFF

	ColorSparkGreenTop    uint32 = 0x381DB954
	ColorSparkGreenBottom uint32 = 0x001DB954
	ColorSparkAmberTop    uint32 = 0x38F59E0B
	ColorSparkAmberBottom uint32 = 0x00F59E0B

	// ColorDWMBorderRef is ColorBorderSubtle encoded as Win32 COLORREF (0x00BBGGRR).
	ColorDWMBorderRef uint32 = 0x00282828
)

// Logical dimensions in 96-DPI pixels.
const (
	LogicalWidth  float32 = 400
	LogicalHeight float32 = 548

	OuterMargin    float32 = 16
	ContentWidth   float32 = 368
	WorkAreaMargin float32 = 12
	BottomPad      float32 = 16

	HeaderHeight           float32 = 56
	TabBarHeight           float32 = 40
	PersistentChromeHeight float32 = HeaderHeight + TabBarHeight
	TabContentHeight       float32 = LogicalHeight - PersistentChromeHeight

	TabIndicatorHeight float32 = 3
	TabIndicatorMinW   float32 = 56
	TabIndicatorPadX   float32 = 16

	ServerHeaderHeight  float32 = 36
	ServerListTop       float32 = PersistentChromeHeight + ServerHeaderHeight
	ServerListBottom    float32 = LogicalHeight - BottomPad
	ServerListHeight    float32 = ServerListBottom - ServerListTop
	ServerRowHeight     float32 = 48
	ServerRowPillHeight float32 = 46
	ServerRowGap        float32 = 2
	ServerMaxNoScroll           = 8

	ScrollbarWidth    float32 = 4
	ScrollbarX        float32 = 390
	ScrollbarMinThumb float32 = 24
	WheelScrollStep   float32 = 48

	SettingsToggleCount         = 6
	SettingsRowHeight   float32 = 38
	SettingsCardPadV    float32 = 4
	SwitchWidth         float32 = 36
	SwitchHeight        float32 = 20
	SwitchThumbSize     float32 = 14
	SwitchThumbOffX     float32 = 3
	SwitchThumbOnX      float32 = 19

	MaxSparklineSamples = 18
)

// Concentric corner radii in logical pixels.
const (
	RadiusWindow        float32 = 8
	RadiusCard          float32 = 12
	RadiusInner         float32 = 8
	RadiusCTA           float32 = 21
	RadiusSecondaryPill float32 = 18
	RadiusHeaderPill    float32 = 12
	RadiusCloseBtn      float32 = 14
	RadiusToggle        float32 = 10
	RadiusPendingPill   float32 = 16
	RadiusUpdatePill    float32 = 16
	RadiusEmptyCTA      float32 = 19
	RadiusScrollbar     float32 = 2
	RadiusIndicator     float32 = 1.5
)

// Typography sizes in logical pixels (GDI+ UnitPixel).
const (
	FontSizeHeroIP      float32 = 20
	FontSizeBrandTitle  float32 = 14
	FontSizeLatencyHero float32 = 14
	FontSizeCTA         float32 = 13
	FontSizeTab         float32 = 13
	FontSizeRowPrimary  float32 = 13
	FontSizeBody        float32 = 12
	FontSizeSectionCap  float32 = 11
	FontSizeBadge       float32 = 11
	FontSizeTimestamp   float32 = 11
)

// PingColor returns the semantic ARGB color for a latency measurement in ms.
func PingColor(ms int) uint32 {
	if ms < 100 {
		return ColorBrandGreenHover
	}
	if ms <= 200 {
		return ColorTextSecondary
	}
	return ColorWarnAmber
}

// ARGBToCOLORREF converts 0xAARRGGBB to Win32 COLORREF 0x00BBGGRR.
func ARGBToCOLORREF(argb uint32) uint32 {
	r := (argb >> 16) & 0xFF
	g := (argb >> 8) & 0xFF
	b := argb & 0xFF
	return (b << 16) | (g << 8) | r
}

// RelativeLuminance computes the WCAG 2.2 relative luminance of an opaque ARGB color.
func RelativeLuminance(argb uint32) float64 {
	r := linearizeChannel(float64((argb>>16)&0xFF) / 255.0)
	g := linearizeChannel(float64((argb>>8)&0xFF) / 255.0)
	b := linearizeChannel(float64(argb&0xFF) / 255.0)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func linearizeChannel(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// ContrastRatio returns the WCAG 2.2 contrast ratio (>= 1.0) between fg and bg.
func ContrastRatio(fg, bg uint32) float64 {
	l1 := RelativeLuminance(fg)
	l2 := RelativeLuminance(bg)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}
