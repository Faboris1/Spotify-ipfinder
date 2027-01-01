//go:build windows

package flyout

import "sync"

// lucideIconID identifies each baked official Lucide icon (lucide.dev, ISC license;
// see internal/flyout/icons/LICENSE-Lucide.txt).
type lucideIconID int

const (
	lucideSearch lucideIconID = iota
	lucideActivity
	lucideRefreshCW
	lucideCloudDownload
	lucideShieldCheck
	lucideShield
	lucideTrash2
	lucideRotateCCW
	lucideFolder
	lucideFileText
	lucidePower
	lucideCircleCheck
	lucideCircleMinus
	lucideCircleX
	lucideTriangleAlert
	lucideCrown
	lucidePlay
	lucideRadio
	lucideArrowUpRight
	lucideX
	lucideIconCount
)

// lucideIconSpecs holds the exact official 0 0 24 24 SVG path and circle
// definitions from lucide.dev (stroke-width 2, round cap/join, zero fill).
var lucideIconSpecs = [lucideIconCount]svgIconSpec{
	lucideSearch: {
		name:    "search",
		paths:   []string{"m21 21-4.34-4.34"},
		circles: []svgCircle{{11, 11, 8}},
	},
	lucideActivity: {
		name:  "activity",
		paths: []string{"M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"},
	},
	lucideRefreshCW: {
		name: "refresh-cw",
		paths: []string{
			"M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8",
			"M21 3v5h-5",
			"M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16",
			"M8 16H3v5",
		},
	},
	lucideCloudDownload: {
		name: "cloud-download",
		paths: []string{
			"M12 21v-8",
			"M5 16.748A7 7 0 1 1 15.71 9h1.79a4.5 4.5 0 0 1 1.5 8.742",
			"m9 18 3 3 3-3",
		},
	},
	lucideShieldCheck: {
		name: "shield-check",
		paths: []string{
			"M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z",
			"m9 12 2 2 4-4",
		},
	},
	lucideShield: {
		name: "shield",
		paths: []string{
			"M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z",
		},
	},
	lucideTrash2: {
		name: "trash-2",
		paths: []string{
			"M10 11v6",
			"M14 11v6",
			"M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6",
			"M3 6h18",
			"M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2",
		},
	},
	lucideRotateCCW: {
		name: "rotate-ccw",
		paths: []string{
			"M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8",
			"M3 3v5h5",
		},
	},
	lucideFolder: {
		name:  "folder",
		paths: []string{"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"},
	},
	lucideFileText: {
		name: "file-text",
		paths: []string{
			"M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z",
			"M14 2v5a1 1 0 0 0 1 1h5",
			"M10 9H8",
			"M16 13H8",
			"M16 17H8",
		},
	},
	lucidePower: {
		name: "power",
		paths: []string{
			"M12 2v10",
			"M18.4 6.6a9 9 0 1 1-12.77.04",
		},
	},
	lucideCircleCheck: {
		name:    "circle-check",
		circles: []svgCircle{{12, 12, 10}},
		paths:   []string{"m16 9-5.5 5.5L8 12"},
	},
	lucideCircleMinus: {
		name:    "circle-minus",
		circles: []svgCircle{{12, 12, 10}},
		paths:   []string{"M8 12h8"},
	},
	lucideCircleX: {
		name:    "circle-x",
		circles: []svgCircle{{12, 12, 10}},
		paths:   []string{"m15 9-6 6", "m9 9 6 6"},
	},
	lucideTriangleAlert: {
		name: "triangle-alert",
		paths: []string{
			"m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3",
			"M12 9v4",
			"M12 17h.01",
		},
	},
	lucideCrown: {
		name: "crown",
		paths: []string{
			"M11.562 3.266a.5.5 0 0 1 .876 0L15.39 8.87a1 1 0 0 0 1.516.294L21.183 5.5a.5.5 0 0 1 .798.519l-2.834 10.246a1 1 0 0 1-.956.734H5.81a1 1 0 0 1-.957-.734L2.02 6.02a.5.5 0 0 1 .798-.519l4.276 3.664a1 1 0 0 0 1.516-.294z",
			"M5 21h14",
		},
	},
	lucidePlay: {
		name:  "play",
		paths: []string{"M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z"},
	},
	lucideRadio: {
		name: "radio",
		paths: []string{
			"M16.247 7.761a6 6 0 0 1 0 8.478",
			"M19.075 4.933a10 10 0 0 1 0 14.134",
			"M4.925 19.067a10 10 0 0 1 0-14.134",
			"M7.753 16.239a6 6 0 0 1 0-8.478",
		},
		circles: []svgCircle{{12, 12, 2}},
	},
	lucideArrowUpRight: {
		name:  "arrow-up-right",
		paths: []string{"M7 7h10v10", "M7 17 17 7"},
	},
	lucideX: {
		name:  "x",
		paths: []string{"M18 6 6 18", "m6 6 12 12"},
	},
}

var (
	lucideCacheOnce       sync.Once
	lucideCache           [lucideIconCount][]svgCmd
	lucideRadioLayersOnce sync.Once
	lucideRadioLayers     [3][]svgCmd
)

// lucideIconCommands returns the cached precompiled command slice for id,
// ensuring frame rendering performs zero SVG string parsing or heap allocation.
func lucideIconCommands(id lucideIconID) []svgCmd {
	if id < 0 || id >= lucideIconCount {
		return nil
	}
	lucideCacheOnce.Do(func() {
		for i := lucideIconID(0); i < lucideIconCount; i++ {
			if cmds, err := compileSVGIcon(lucideIconSpecs[i]); err == nil {
				lucideCache[i] = cmds
			}
		}
	})
	return lucideCache[id]
}

// lucideRadioLayerCommands returns precompiled command slices for the 3
// concentric lucideRadio layers: [0] center dot, [1] inner arcs, [2] outer arcs.
func lucideRadioLayerCommands() [3][]svgCmd {
	lucideRadioLayersOnce.Do(func() {
		specs := [3]svgIconSpec{
			{
				name:    "radio-dot",
				circles: []svgCircle{{12, 12, 2}},
			},
			{
				name: "radio-inner",
				paths: []string{
					"M16.247 7.761a6 6 0 0 1 0 8.478",
					"M7.753 16.239a6 6 0 0 1 0-8.478",
				},
			},
			{
				name: "radio-outer",
				paths: []string{
					"M19.075 4.933a10 10 0 0 1 0 14.134",
					"M4.925 19.067a10 10 0 0 1 0-14.134",
				},
			},
		}
		for i := range specs {
			if cmds, err := compileSVGIcon(specs[i]); err == nil {
				lucideRadioLayers[i] = cmds
			}
		}
	})
	return lucideRadioLayers
}

func drawLucideIcon(gp *gpGraphics, id lucideIconID, cx, cy, size float32, argb uint32) {
	drawSVGCommands(gp, lucideIconCommands(id), cx, cy, size, argb)
}
