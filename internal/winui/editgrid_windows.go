package winui

import (
	"image"
	"image/color"
	"slices"
	"strconv"
	"unsafe"

	apptheme "quailcrate/internal/theme"
)

const (
	editGridClass         = "QuailCrateEditGrid"
	widgetGridStepDip     = 24 // Minor grid cell in DIP (exact integer pixels at 100/125/150/175/200% DPI)
	widgetGridMajorEvery  = 4  // Major grid line every 4 minor cells (96 DIP)
	widgetGridSnapDistDip = 10 // Magnetic snap radius for neighbor and work-area edges in edit mode
	widgetDragDeadzoneDip = 4  // Minimum pointer travel before edit-mode live snapping activates
)

type snapGuideKind uint8

const (
	snapGuideNone     snapGuideKind = iota
	snapGuideGrid                   // Snapped to a desktop grid line
	snapGuideEdge                   // Snapped to monitor work-area edge or inset margin
	snapGuideNeighbor               // Aligned to another widget's edge or standard gap
)

type snapGuideLine struct {
	vertical  bool // true = vertical line (X coordinate), false = horizontal line (Y coordinate)
	pos       int32
	spanStart int32
	spanEnd   int32
	kind      snapGuideKind
}

type widgetSnapResult struct {
	rect     rect
	snappedX bool
	snappedY bool
	guides   []snapGuideLine
}

type editGridColors struct {
	scrim         color.NRGBA
	minorLine     color.NRGBA
	majorLine     color.NRGBA
	crosshair     color.NRGBA
	frameBorder   color.NRGBA
	cornerBracket color.NRGBA
	gridGuide     color.NRGBA
	neighborGuide color.NRGBA
	highContrast  bool
}

type editGridBaseKey struct {
	width  int32
	height int32
	dpi    int32
	colors editGridColors
}

type editGridMonitor struct {
	id         string
	work       rect
	dpi        int32
	hwnd       uintptr
	dib        dibSurface
	baseKey    editGridBaseKey
	basePix    []byte
	preview    []snapGuideLine
	hasPreview bool
	visible    bool
}

type editGridManager struct {
	overlays []*editGridMonitor
	byWindow map[uintptr]*editGridMonitor
	preview  []snapGuideLine
}

func editGridColorsFromResolved(res apptheme.Resolved, highContrast bool) editGridColors {
	if highContrast {
		hc := highContrastPalette()
		bg := gioColor(hc.background)
		border := gioColor(hc.border)
		accent := gioColor(hc.accent)
		return editGridColors{
			scrim:         apptheme.WithAlpha(bg, 44),
			minorLine:     apptheme.WithAlpha(border, 120),
			majorLine:     apptheme.WithAlpha(border, 190),
			crosshair:     apptheme.WithAlpha(accent, 235),
			frameBorder:   apptheme.WithAlpha(accent, 210),
			cornerBracket: apptheme.WithAlpha(accent, 255),
			gridGuide:     apptheme.WithAlpha(accent, 240),
			neighborGuide: apptheme.WithAlpha(border, 245),
			highContrast:  true,
		}
	}

	p := res.Palette
	if p.IsDark() {
		return editGridColors{
			scrim:         apptheme.WithAlpha(p.Background, 36),
			minorLine:     apptheme.WithAlpha(apptheme.Blend(p.Secondary, p.Accent, 0.38), 52),
			majorLine:     apptheme.WithAlpha(apptheme.Blend(p.Secondary, p.Accent, 0.62), 94),
			crosshair:     apptheme.WithAlpha(p.Accent, 185),
			frameBorder:   apptheme.WithAlpha(p.Accent, 112),
			cornerBracket: apptheme.WithAlpha(p.Accent, 215),
			gridGuide:     apptheme.WithAlpha(p.Accent, 195),
			neighborGuide: apptheme.WithAlpha(p.Weekend, 230),
		}
	}

	return editGridColors{
		scrim:         apptheme.WithAlpha(p.Background, 34),
		minorLine:     apptheme.WithAlpha(apptheme.Blend(p.Secondary, p.Accent, 0.42), 58),
		majorLine:     apptheme.WithAlpha(apptheme.Blend(p.Secondary, p.Accent, 0.68), 104),
		crosshair:     apptheme.WithAlpha(p.Accent, 195),
		frameBorder:   apptheme.WithAlpha(p.Accent, 122),
		cornerBracket: apptheme.WithAlpha(p.Accent, 225),
		gridGuide:     apptheme.WithAlpha(p.Accent, 205),
		neighborGuide: apptheme.WithAlpha(p.Weekend, 230),
	}
}

func (u *UI) editGridColors() editGridColors {
	res := u.appearance.Resolve(apptheme.ComponentGlobal)
	return editGridColorsFromResolved(res, isSystemHighContrast())
}

func editGridStepPx(dpi int32) int32 {
	if dpi <= 0 {
		dpi = 96
	}
	return max(int32(8), scale(widgetGridStepDip, dpi))
}

func nearestGridLine(value, origin, step int32) int32 {
	if step <= 0 {
		return value
	}
	diff := value - origin
	if diff >= 0 {
		return origin + ((diff + step/2) / step * step)
	}
	return origin - (((-diff) + step/2) / step * step)
}

func (u *UI) isEditGridWindow(hwnd uintptr) bool {
	return hwnd != 0 && u.editGrid.byWindow != nil && u.editGrid.byWindow[hwnd] != nil
}

func (u *UI) editGridProcedure(hwnd, msg, wParam, lParam uintptr) (uintptr, bool) {
	switch msg {
	case wmEraseBkgnd:
		return 1, true
	case wmNcHitTest:
		return ^uintptr(0), true // HTTRANSPARENT
	case wmMouseActivate:
		return 3, true // MA_NOACTIVATE
	case wmWindowPosChanging:
		if !u.adjustingDesktopZ {
			change := nativePointer[windowPosition](lParam)
			change.Flags |= swpNoZOrder
		}
	default:
		return 0, false
	}
	return 0, true
}

func (u *UI) syncEditGrid() {
	if !u.editing {
		u.clearEditGrid()
		return
	}
	u.refreshMonitors()
	if len(u.monitors) == 0 {
		u.clearEditGrid()
		return
	}

	colors := u.editGridColors()
	existing := make(map[string]*editGridMonitor, len(u.editGrid.overlays))
	for _, ov := range u.editGrid.overlays {
		existing[ov.id] = ov
	}
	if u.editGrid.byWindow == nil {
		u.editGrid.byWindow = make(map[uintptr]*editGridMonitor, len(u.monitors))
	}

	next := make([]*editGridMonitor, 0, len(u.monitors))
	used := make(map[string]bool, len(u.monitors))
	createdAny := false

	for idx, m := range u.monitors {
		work := m.info.Work
		if work.width() < 2 || work.height() < 2 {
			continue
		}
		id := m.id
		if id == "" {
			id = strconv.Itoa(idx)
		}
		dpi := m.dpi
		if dpi <= 0 {
			dpi = 96
		}
		ov := existing[id]
		if ov == nil {
			ov = &editGridMonitor{id: id}
		}
		used[id] = true
		ov.work = work
		ov.dpi = dpi

		if ov.hwnd == 0 && u.module != 0 {
			ex := uintptr(wsExToolWindow | wsExLayered | wsExTransparent | wsExNoActivate)
			h, err := window(editGridClass, "", ex, wsPopup, work, 0, 0, u.module)
			if err != nil {
				continue
			}
			ov.hwnd = h
			u.editGrid.byWindow[h] = ov
			createdAny = true
		}
		if ov.hwnd == 0 {
			continue
		}
		next = append(next, ov)
		u.presentEditGridMonitor(ov, colors, u.editGrid.preview, true)
	}

	for id, ov := range existing {
		if !used[id] {
			u.destroyEditGridMonitor(ov)
		}
	}
	u.editGrid.overlays = next
	if createdAny {
		u.desktopZDirty = true
	}
}

func (u *UI) setEditGridPreview(guides []snapGuideLine) {
	if !u.editing {
		u.editGrid.preview = nil
		return
	}
	if slices.Equal(u.editGrid.preview, guides) {
		return
	}
	u.editGrid.preview = guides
	if len(u.editGrid.overlays) == 0 {
		return
	}
	colors := u.editGridColors()
	for _, ov := range u.editGrid.overlays {
		u.presentEditGridMonitor(ov, colors, guides, false)
	}
}

func (u *UI) clearEditGridPreview() {
	u.setEditGridPreview(nil)
}

func (u *UI) clearEditGrid() {
	u.editGrid.preview = nil
	for _, ov := range u.editGrid.overlays {
		u.destroyEditGridMonitor(ov)
	}
	u.editGrid.overlays = nil
	if u.editGrid.byWindow != nil {
		clear(u.editGrid.byWindow)
	}
}

func (u *UI) destroyEditGridMonitor(ov *editGridMonitor) {
	if ov == nil {
		return
	}
	ov.dib.release()
	ov.basePix = nil
	if ov.hwnd != 0 {
		if u.editGrid.byWindow != nil {
			delete(u.editGrid.byWindow, ov.hwnd)
		}
		if validWindow(ov.hwnd) {
			destroyWindow.Call(ov.hwnd)
		}
		ov.hwnd = 0
	}
	ov.visible = false
}

func editGridGuidesForMonitor(work rect, guides []snapGuideLine) []snapGuideLine {
	var local []snapGuideLine
	for _, g := range guides {
		low, high := work.Top, work.Bottom
		if g.vertical {
			low, high = work.Left, work.Right
		}
		if g.pos >= low-2 && g.pos <= high+2 {
			local = append(local, g)
		}
	}
	return local
}

func (u *UI) presentEditGridMonitor(ov *editGridMonitor, colors editGridColors, guides []snapGuideLine, forceGeometry bool) {
	if ov == nil || ov.hwnd == 0 {
		return
	}
	w, h := ov.work.width(), ov.work.height()
	if w < 2 || h < 2 {
		return
	}
	baseKey := editGridBaseKey{width: w, height: h, dpi: ov.dpi, colors: colors}
	baseChanged := baseKey != ov.baseKey || len(ov.basePix) != int(w)*int(h)*4
	localGuides := editGridGuidesForMonitor(ov.work, guides)
	previewChanged := !ov.hasPreview || !slices.Equal(ov.preview, localGuides)

	if !baseChanged && !previewChanged && !forceGeometry && ov.visible {
		return
	}

	byteLen := int(w) * int(h) * 4
	if baseChanged {
		if len(ov.basePix) != byteLen {
			ov.basePix = make([]byte, byteLen)
		}
		renderEditGridBase(ov.basePix, int(w), int(h), ov.dpi, colors)
		ov.baseKey = baseKey
	}

	if !ov.dib.ensureDIB(image.Pt(int(w), int(h))) {
		return
	}
	dst := unsafe.Slice((*byte)(unsafe.Pointer(ov.dib.dibBits)), byteLen)
	copy(dst, ov.basePix)
	renderEditGridSnapOverlay(dst, int(w), int(h), ov.work, ov.dpi, colors, localGuides)

	ptDst := point{ov.work.Left, ov.work.Top}
	sz := point{w, h}
	ptSrc := point{}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		SourceConstantAlpha: 255,
		AlphaFormat:         acSrcAlpha,
	}
	if ok, _, _ := updateLayeredWindow.Call(
		ov.hwnd, 0,
		uintptr(unsafe.Pointer(&ptDst)),
		uintptr(unsafe.Pointer(&sz)),
		ov.dib.dibDC,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	); ok != 0 {
		ov.preview = localGuides
		ov.hasPreview = true
	}
	if !ov.visible {
		showWindow.Call(ov.hwnd, swShowNoActivate)
		ov.visible = true
	}
}

// snapWidgetEditRect chooses a target and guide on each axis from the desktop
// grid, the monitor work area, and nearby widget edges and standard gaps.
func snapWidgetEditRect(work rect, neighbors []rect, r rect, dpi int32, resizing bool) widgetSnapResult {
	res := widgetSnapResult{rect: r}
	if work.width() <= 0 || work.height() <= 0 {
		return res
	}
	if dpi <= 0 {
		dpi = 96
	}
	step := editGridStepPx(dpi)
	gap := scale(widgetGap, dpi)
	thresh := scale(widgetGridSnapDistDip, dpi)

	type axisCandidate struct {
		delta int32
		dist  int32
		guide snapGuideLine
	}

	// Find the best magnetic candidate (neighbor edge/gap or work-area edge/margin)
	// for a given coordinate along one axis.
	bestMagnetic := func(value, edgeLow, edgeHigh int32, vertical, isStartEdge bool) (axisCandidate, bool) {
		best := axisCandidate{dist: thresh + 1}
		consider := func(pos int32, kind snapGuideKind, spanStart, spanEnd int32) {
			delta := pos - value
			dist := abs32(delta)
			if dist > thresh {
				return
			}
			// Prefer strictly closer targets; on exact tie prefer neighbor over work edge.
			if dist < best.dist || (dist == best.dist && kind == snapGuideNeighbor && best.guide.kind != snapGuideNeighbor) {
				best = axisCandidate{
					delta: delta, dist: dist,
					guide: snapGuideLine{vertical: vertical, pos: pos, kind: kind, spanStart: spanStart, spanEnd: spanEnd},
				}
			}
		}

		workCrossA, workCrossB := work.Top, work.Bottom
		if !vertical {
			workCrossA, workCrossB = work.Left, work.Right
		}
		if isStartEdge {
			consider(edgeLow, snapGuideEdge, workCrossA, workCrossB)
			consider(edgeLow+gap, snapGuideEdge, workCrossA, workCrossB)
		} else {
			consider(edgeHigh, snapGuideEdge, workCrossA, workCrossB)
			consider(edgeHigh-gap, snapGuideEdge, workCrossA, workCrossB)
		}

		for _, n := range neighbors {
			nA, nB := n.Top, n.Bottom
			nCrossA, nCrossB := n.Left, n.Right
			if vertical {
				nA, nB = n.Left, n.Right
				nCrossA, nCrossB = n.Top, n.Bottom
			}
			consider(nA, snapGuideNeighbor, nCrossA, nCrossB)
			consider(nB, snapGuideNeighbor, nCrossA, nCrossB)
			if isStartEdge {
				// Start edge (Left/Top) placed gap after neighbor's end edge (Right/Bottom).
				consider(nB+gap, snapGuideNeighbor, nCrossA, nCrossB)
			} else {
				// End edge (Right/Bottom) placed gap before neighbor's start edge (Left/Top).
				consider(nA-gap, snapGuideNeighbor, nCrossA, nCrossB)
			}
		}
		return best, best.dist <= thresh
	}

	// Pick between magnetic candidates and the nearest grid line on one axis.
	resolveAxis := func(startVal, endVal, workLow, workHigh int32, vertical bool) (int32, snapGuideLine) {
		gridAnchor := startVal
		var mag axisCandidate
		var hasMag bool

		if resizing {
			// Resizing anchors Left/Top and snaps Right/Bottom.
			gridAnchor = endVal
			mag, hasMag = bestMagnetic(endVal, workLow, workHigh, vertical, false)
		} else {
			// Moving considers magnetic targets for both start and end edges.
			magStart, okStart := bestMagnetic(startVal, workLow, workHigh, vertical, true)
			magEnd, okEnd := bestMagnetic(endVal, workLow, workHigh, vertical, false)
			switch {
			case okStart && (!okEnd || magStart.dist <= magEnd.dist):
				mag, hasMag = magStart, true
			case okEnd:
				mag, hasMag = magEnd, true
			}
		}

		gridPos := nearestGridLine(gridAnchor, workLow, step)
		gridDelta := gridPos - gridAnchor

		if hasMag && mag.dist <= abs32(gridDelta) {
			return mag.delta, mag.guide
		}
		return gridDelta, snapGuideLine{vertical: vertical, pos: gridPos, kind: snapGuideGrid}
	}

	dx, guideX := resolveAxis(r.Left, r.Right, work.Left, work.Right, true)
	dy, guideY := resolveAxis(r.Top, r.Bottom, work.Top, work.Bottom, false)
	res.rect.Right += dx
	res.rect.Bottom += dy
	if !resizing {
		res.rect.Left += dx
		res.rect.Top += dy
	}

	// Use the final card bounds for the highlighted span on each guide.
	switch guideX.kind {
	case snapGuideGrid:
		guideX.spanStart, guideX.spanEnd = res.rect.Top, res.rect.Bottom
	case snapGuideNeighbor:
		guideX.spanStart = min(guideX.spanStart, res.rect.Top)
		guideX.spanEnd = max(guideX.spanEnd, res.rect.Bottom)
	}
	switch guideY.kind {
	case snapGuideGrid:
		guideY.spanStart, guideY.spanEnd = res.rect.Left, res.rect.Right
	case snapGuideNeighbor:
		guideY.spanStart = min(guideY.spanStart, res.rect.Left)
		guideY.spanEnd = max(guideY.spanEnd, res.rect.Right)
	}
	res.snappedX, res.snappedY = true, true
	res.guides = []snapGuideLine{guideX, guideY}
	return res
}

type premulPixel struct {
	b, g, r, a uint8
}

func toPremul(c color.NRGBA) premulPixel {
	a := uint32(c.A)
	return premulPixel{
		b: uint8((uint32(c.B)*a + 127) / 255),
		g: uint8((uint32(c.G)*a + 127) / 255),
		r: uint8((uint32(c.R)*a + 127) / 255),
		a: c.A,
	}
}

func blendPixelAt(dst []byte, off int, src premulPixel) {
	if src.a == 0 {
		return
	}
	if src.a == 255 {
		dst[off] = src.b
		dst[off+1] = src.g
		dst[off+2] = src.r
		dst[off+3] = 255
		return
	}
	inv := uint32(255 - src.a)
	outA := uint32(src.a) + (uint32(dst[off+3])*inv+127)/255
	if outA > 255 {
		outA = 255
	}
	outB := uint32(src.b) + (uint32(dst[off])*inv+127)/255
	outG := uint32(src.g) + (uint32(dst[off+1])*inv+127)/255
	outR := uint32(src.r) + (uint32(dst[off+2])*inv+127)/255
	if outB > outA {
		outB = outA
	}
	if outG > outA {
		outG = outA
	}
	if outR > outA {
		outR = outA
	}
	dst[off] = uint8(outB)
	dst[off+1] = uint8(outG)
	dst[off+2] = uint8(outR)
	dst[off+3] = uint8(outA)
}

func blendFillRect(dst []byte, w, h int, x0, y0, x1, y1 int, src premulPixel) {
	if src.a == 0 {
		return
	}
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}
	stride := w * 4
	for y := y0; y < y1; y++ {
		off := y*stride + x0*4
		for x := x0; x < x1; x++ {
			blendPixelAt(dst, off, src)
			off += 4
		}
	}
}

// renderEditGridBase renders the static per-monitor themed layout grid into dst
// (premultiplied 32-bit BGRA for Win32 UpdateLayeredWindow).
func renderEditGridBase(dst []byte, w, h int, dpi int32, colors editGridColors) {
	if w <= 0 || h <= 0 || len(dst) < w*h*4 {
		return
	}
	scrim := toPremul(colors.scrim)
	if scrim.a == 0 {
		clear(dst[:w*h*4])
	} else {
		// Fast fill first row then copy row-by-row.
		rowBytes := w * 4
		for x := 0; x < rowBytes; x += 4 {
			dst[x] = scrim.b
			dst[x+1] = scrim.g
			dst[x+2] = scrim.r
			dst[x+3] = scrim.a
		}
		firstRow := dst[:rowBytes]
		for y := 1; y < h; y++ {
			copy(dst[y*rowBytes:(y+1)*rowBytes], firstRow)
		}
	}

	step := int(editGridStepPx(dpi))
	minor := toPremul(colors.minorLine)
	major := toPremul(colors.majorLine)
	cross := toPremul(colors.crosshair)
	stride := w * 4

	// Vertical minor & major grid lines.
	for idx, x := 1, step; x < w-1; idx, x = idx+1, x+step {
		p := minor
		if idx%widgetGridMajorEvery == 0 {
			p = major
		}
		if p.a == 0 {
			continue
		}
		off := x * 4
		for y := 1; y < h-1; y++ {
			blendPixelAt(dst, y*stride+off, p)
		}
	}

	// Horizontal minor & major grid lines.
	for idx, y := 1, step; y < h-1; idx, y = idx+1, y+step {
		p := minor
		if idx%widgetGridMajorEvery == 0 {
			p = major
		}
		if p.a == 0 {
			continue
		}
		rowOff := y * stride
		for x := 1; x < w-1; x++ {
			blendPixelAt(dst, rowOff+x*4, p)
		}
	}

	// Crisp '+' intersection marks at major grid nodes using the theme Accent.
	if cross.a > 0 {
		arm := max(2, int(scale(3, dpi)))
		majorStep := step * widgetGridMajorEvery
		for y := majorStep; y < h-1; y += majorStep {
			for x := majorStep; x < w-1; x += majorStep {
				blendFillRect(dst, w, h, x-arm, y, x+arm+1, y+1, cross)
				blendFillRect(dst, w, h, x, y-arm, x+1, y, cross)
				blendFillRect(dst, w, h, x, y+1, x+1, y+arm+1, cross)
			}
		}
	}

	// Subtle outer work-area frame border.
	frame := toPremul(colors.frameBorder)
	borderW := max(1, int(scale(1, dpi)))
	blendFillRect(dst, w, h, 0, 0, w, borderW, frame)
	blendFillRect(dst, w, h, 0, h-borderW, w, h, frame)
	blendFillRect(dst, w, h, 0, borderW, borderW, h-borderW, frame)
	blendFillRect(dst, w, h, w-borderW, borderW, w, h-borderW, frame)

	// Geek HUD corner brackets matching QuailCrate's panel language.
	bracket := toPremul(colors.cornerBracket)
	arm := max(10, int(scale(18, dpi)))
	thick := max(2, int(scale(2, dpi)))
	// Top-left
	blendFillRect(dst, w, h, 0, 0, arm, thick, bracket)
	blendFillRect(dst, w, h, 0, thick, thick, arm, bracket)
	// Top-right
	blendFillRect(dst, w, h, w-arm, 0, w, thick, bracket)
	blendFillRect(dst, w, h, w-thick, thick, w, arm, bracket)
	// Bottom-left
	blendFillRect(dst, w, h, 0, h-thick, arm, h, bracket)
	blendFillRect(dst, w, h, 0, h-arm, thick, h-thick, bracket)
	// Bottom-right
	blendFillRect(dst, w, h, w-arm, h-thick, w, h, bracket)
	blendFillRect(dst, w, h, w-thick, h-arm, w, h-thick, bracket)
}

// renderEditGridSnapOverlay highlights the line chosen for each snapped axis.
func renderEditGridSnapOverlay(dst []byte, w, h int, work rect, dpi int32, colors editGridColors, guides []snapGuideLine) {
	if len(guides) == 0 || w <= 0 || h <= 0 || len(dst) < w*h*4 {
		return
	}
	if dpi <= 0 {
		dpi = 96
	}
	lineW := max(1, int(scale(1, dpi)))
	edgeW := max(2, int(scale(2, dpi)))
	gridPad := int(scale(48, dpi))

	for _, g := range guides {
		baseCol := colors.gridGuide
		pad := 0
		if g.kind == snapGuideNeighbor {
			baseCol = colors.neighborGuide
		} else if g.kind == snapGuideGrid {
			pad = gridPad
		}
		softCol := toPremul(apptheme.WithAlpha(baseCol, uint8(int(baseCol.A)*48/100)))
		strongCol := toPremul(baseCol)

		if g.vertical {
			lx := int(g.pos - work.Left)
			if lx == w {
				lx = w - 1
			}
			if lx < -edgeW || lx >= w+edgeW {
				continue
			}
			if g.kind == snapGuideEdge {
				x0 := max(0, min(w-edgeW, lx))
				if lx >= w-edgeW {
					x0 = w - edgeW
				}
				blendFillRect(dst, w, h, x0, 0, x0+edgeW, h, strongCol)
			} else {
				blendFillRect(dst, w, h, lx, 0, lx+lineW, h, softCol)
				s0 := int(g.spanStart-work.Top) - pad
				s1 := int(g.spanEnd-work.Top) + pad
				blendFillRect(dst, w, h, lx, s0, lx+lineW, s1, strongCol)
			}
		} else {
			ly := int(g.pos - work.Top)
			if ly == h {
				ly = h - 1
			}
			if ly < -edgeW || ly >= h+edgeW {
				continue
			}
			if g.kind == snapGuideEdge {
				y0 := max(0, min(h-edgeW, ly))
				if ly >= h-edgeW {
					y0 = h - edgeW
				}
				blendFillRect(dst, w, h, 0, y0, w, y0+edgeW, strongCol)
			} else {
				blendFillRect(dst, w, h, 0, ly, w, ly+lineW, softCol)
				s0 := int(g.spanStart-work.Left) - pad
				s1 := int(g.spanEnd-work.Left) + pad
				blendFillRect(dst, w, h, s0, ly, s1, ly+lineW, strongCol)
			}
		}
	}
}
