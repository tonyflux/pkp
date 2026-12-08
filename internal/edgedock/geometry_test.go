package edgedock

import (
	"math"
	"testing"
)

func TestComputePhysicalEdgeRect(t *testing.T) {
	cases := []struct {
		name                             string
		monL, monR, workT, workB, w, h   int
		dpi                              int
		left                             bool
		yRatio                           float64
		wantX, wantY, wantW, wantH       int
	}{
		{
			name:  "100% DPI right idle",
			monL:  0, monR: 1920, workT: 0, workB: 1032, w: 56, h: 348, dpi: 96, left: false, yRatio: 0.5,
			wantX: 1864, wantY: 342, wantW: 56, wantH: 348,
		},
		{
			name:  "100% DPI right collapsed",
			monL:  0, monR: 1920, workT: 0, workB: 1032, w: 18, h: 76, dpi: 96, left: false, yRatio: 0.5,
			wantX: 1902, wantY: 478, wantW: 18, wantH: 76,
		},
		{
			name:  "100% DPI right expanded",
			monL:  0, monR: 1920, workT: 0, workB: 1032, w: 276, h: 348, dpi: 96, left: false, yRatio: 0.5,
			wantX: 1644, wantY: 342, wantW: 276, wantH: 348,
		},
		{
			name:  "100% DPI left idle",
			monL:  0, monR: 1920, workT: 0, workB: 1032, w: 56, h: 348, dpi: 96, left: true, yRatio: 0.0,
			wantX: 0, wantY: 0, wantW: 56, wantH: 348,
		},
		{
			name:  "200% Retina DPI right idle flush",
			monL:  0, monR: 2560, workT: 0, workB: 1520, w: 56, h: 348, dpi: 192, left: false, yRatio: 0.5,
			wantX: 2448, wantY: 412, wantW: 112, wantH: 696,
		},
		{
			name:  "150% DPI rounding",
			monL:  0, monR: 3840, workT: 0, workB: 2088, w: 56, h: 348, dpi: 144, left: false, yRatio: 1.0,
			wantX: 3756, wantY: 1566, wantW: 84, wantH: 522,
		},
		{
			name:  "negative left monitor right edge with top taskbar",
			monL:  -2560, monR: 0, workT: 48, workB: 1440, w: 56, h: 348, dpi: 96, left: false, yRatio: 0.0,
			wantX: -56, wantY: 48, wantW: 56, wantH: 348,
		},
		{
			name:  "negative left monitor left edge",
			monL:  -2560, monR: 0, workT: 48, workB: 1440, w: 56, h: 348, dpi: 96, left: true, yRatio: 1.0,
			wantX: -2560, wantY: 1092, wantW: 56, wantH: 348,
		},
		{
			name:  "yRatio clamped below zero and above one",
			monL:  0, monR: 1920, workT: 0, workB: 1000, w: 56, h: 348, dpi: 96, left: false, yRatio: -1.0,
			wantX: 1864, wantY: 0, wantW: 56, wantH: 348,
		},
		{
			name:  "yRatio clamped above one",
			monL:  0, monR: 1920, workT: 0, workB: 1000, w: 56, h: 348, dpi: 96, left: false, yRatio: 2.0,
			wantX: 1864, wantY: 652, wantW: 56, wantH: 348,
		},
		{
			name:  "yRatio NaN falls back to 0.5",
			monL:  0, monR: 1920, workT: 0, workB: 1000, w: 56, h: 348, dpi: 96, left: false, yRatio: math.NaN(),
			wantX: 1864, wantY: 326, wantW: 56, wantH: 348,
		},
		{
			name:  "short work area clamps top to workTop",
			monL:  0, monR: 1920, workT: 40, workB: 240, w: 56, h: 348, dpi: 96, left: false, yRatio: 0.8,
			wantX: 1864, wantY: 40, wantW: 56, wantH: 348,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x, y, w, h := computePhysicalEdgeRect(tc.monL, tc.monR, tc.workT, tc.workB, tc.w, tc.h, tc.dpi, tc.left, tc.yRatio)
			if x != tc.wantX || y != tc.wantY || w != tc.wantW || h != tc.wantH {
				t.Fatalf("got (%d, %d, %d, %d), want (%d, %d, %d, %d)", x, y, w, h, tc.wantX, tc.wantY, tc.wantW, tc.wantH)
			}
		})
	}
}

func TestComputeLogicalScreenMetrics(t *testing.T) {
	sw, wh := computeLogicalScreenMetrics(0, 2560, 0, 1520, 192)
	if sw != 1280 || wh != 760 {
		t.Fatalf("200%% DPI metrics = (%d, %d), want (1280, 760)", sw, wh)
	}

	sw, wh = computeLogicalScreenMetrics(-1920, 0, 40, 1080, 0)
	if sw != 1920 || wh != 1040 {
		t.Fatalf("fallback DPI metrics = (%d, %d), want (1920, 1040)", sw, wh)
	}
}
