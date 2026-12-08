package edgedock

import "math"

func clampYRatio(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.5
	}
	return min(max(v, 0.0), 1.0)
}

func dpiScale(dpi int) float64 {
	if dpi <= 0 {
		return 1.0
	}
	return float64(dpi) / 96.0
}

// computePhysicalEdgeRect converts DIP dock bounds to physical Win32 screen coordinates
// anchored flush to the left or right monitor edge and clamped within the work area.
func computePhysicalEdgeRect(monLeft, monRight, workTop, workBottom, width, height, dpi int, left bool, yRatio float64) (x, y, physW, physH int) {
	scale := dpiScale(dpi)
	physW = max(int(math.Round(float64(width)*scale)), 1)
	physH = max(int(math.Round(float64(height)*scale)), 1)

	x = monRight - physW
	if left {
		x = monLeft
	}

	workH := max(workBottom-workTop, 0)
	availH := max(workH-physH, 0)
	y = workTop + int(math.Round(float64(availH)*clampYRatio(yRatio)))
	if workH >= physH {
		y = min(max(y, workTop), workBottom-physH)
	} else {
		y = workTop
	}
	return x, y, physW, physH
}

// computeLogicalScreenMetrics converts physical monitor bounds and work area height to DIPs.
func computeLogicalScreenMetrics(monLeft, monRight, workTop, workBottom, dpi int) (screenW, workH int) {
	scale := dpiScale(dpi)
	screenW = max(int(math.Round(float64(monRight-monLeft)/scale)), 0)
	workH = max(int(math.Round(float64(workBottom-workTop)/scale)), 0)
	return screenW, workH
}
