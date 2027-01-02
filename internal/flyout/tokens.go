// Package flyout provides the platform-independent core for the native
// Spotify Encore Dark tray flyout: design tokens, motion engine, state model,
// keyboard navigation, and 400x548 logical layout geometry.
package flyout

// Spotify Encore Dark palette in GDI+ ARGB (0xAARRGGBB) format.
const (
	ColorBgCanvas            uint32 = 0xFF121212
	ColorBgCard              uint32 = 0xFF181818
	ColorBgElevated          uint32 = 0xFF282828
	ColorBgElevatedHover     uint32 = 0xFF333333
	ColorBgRowHover          uint32 = 0xFF222222
	ColorBgActiveTint        uint32 = 0xFF1A2E22
	ColorBgActiveRowHover    uint32 = 0xFF213A2B
	ColorBgCanvasTransparent uint32 = 0x00121212
	ColorVersionHoverUpd     uint32 = 0xFF332816
	ColorBgPendingTint       uint32 = 0xFF261E11
	ColorBgErrorTint         uint32 = 0xFF2A1719
	ColorBgUpdateTint        uint32 = 0xFF14261B
	ColorQuickOKTint         uint32 = 0xFF162D1F
	ColorQuickFailTint       uint32 = 0xFF2D1619

	ColorSystemChipBg             uint32 = 0xFF222222
	ColorSystemChipHoverBg        uint32 = 0xFF2C2C2C
	ColorSystemChipBorder         uint32 = 0xFF2E2E2E
	ColorSystemChipHoverBorder    uint32 = 0xFF3E3E3E
	ColorSystemChipFg             uint32 = 0xFFC4C4C4
	ColorSystemRestoreHoverBg     uint32 = 0xFF2A2122
	ColorSystemRestoreHoverBorder uint32 = 0x59E57A84
	ColorSystemRestoreHoverText   uint32 = 0xFFF4EAEB
	ColorSystemRestoreHoverIcon   uint32 = 0xFFE57A84
	ColorSystemElevBg             uint32 = 0xFF241D12
	ColorSystemElevHoverBg        uint32 = 0xFF2F2516
	ColorSystemElevBorder         uint32 = 0x55F59E0B
	ColorSystemElevFg             uint32 = 0xFFF5A623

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
	ColorUtilQuitFg      uint32 = 0xFFD9727B // 5.38:1 on ColorBgErrorTint.
	ColorUtilQuitHoverBg uint32 = 0xFF341A1D // ColorErrorRed is 5.00:1 here.
	ColorUtilQuitBorder  uint32 = 0x66F15E6C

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

	TabIndicatorHeight float32 = 3
	TabIndicatorMinW   float32 = 56

	ServerHeaderHeight  float32 = 36
	ServerListTop       float32 = PersistentChromeHeight + ServerHeaderHeight
	ServerListBottom    float32 = LogicalHeight - BottomPad
	ServerListHeight    float32 = ServerListBottom - ServerListTop
	ServerRowHeight     float32 = 48
	ServerRowPillHeight float32 = 46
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

	SystemCardY        float32 = 358
	SystemCardH        float32 = 120
	SystemRowHeight    float32 = 56
	SystemChipHeight   float32 = 28
	RadiusSystemChip   float32 = 14
	SystemChipGap      float32 = 6
	SystemRemoveChipW  float32 = 92
	SystemRestoreChipW float32 = 114
	SystemElevChipW    float32 = 104
	SystemChipIconSize float32 = 12
	SystemChipIconGap  float32 = 4
	SystemElevIconGap  float32 = 5

	UtilBarY          float32 = 494
	UtilBarHeight     float32 = 38
	UtilBarRadius     float32 = 19
	UtilDockGap       float32 = 8
	UtilDividerHeight float32 = 18
	UtilFolderW       float32 = 82
	UtilLogW          float32 = 92
	UtilUpdateW       float32 = 102
	UtilQuitW         float32 = 84
	UtilIconSize      float32 = 14
	UtilIconGap       float32 = 5
	UtilMinPadX       float32 = 8

	MaxSparklineSamples = 18

	ServersPingIntervalMs uint32 = 30000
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
	FontSizeHeroIP         float32 = 20
	FontSizeBrandTitle     float32 = 16.5
	FontSizeLatencyHero    float32 = 14
	FontSizeCTA            float32 = 13
	FontSizeTab            float32 = 13
	FontSizeRowPrimary     float32 = 13
	FontSizeSystemRowTitle float32 = 12.5
	FontSizeBody           float32 = 12
	FontSizeSystemChip     float32 = 11.5
	FontSizeSectionCap     float32 = 11
	FontSizeBadge          float32 = 11
	FontSizeTimestamp      float32 = 11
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
