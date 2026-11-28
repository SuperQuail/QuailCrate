package winui

import (
	"image/color"
	"runtime"
	"testing"

	"quailcrate/internal/gioui"
	apptheme "quailcrate/internal/theme"
)

func assertPremultipliedBGRA(t *testing.T, pix []byte) {
	t.Helper()
	if len(pix)%4 != 0 {
		t.Fatalf("buffer length %d is not a multiple of 4", len(pix))
	}
	for i := 0; i < len(pix); i += 4 {
		b, g, r, a := pix[i], pix[i+1], pix[i+2], pix[i+3]
		if b > a || g > a || r > a {
			t.Fatalf("non-premultiplied BGRA pixel at byte %d: B=%d G=%d R=%d A=%d", i, b, g, r, a)
		}
	}
}

func bgraAt(pix []byte, w, x, y int) (b, g, r, a uint8) {
	off := (y*w + x) * 4
	return pix[off], pix[off+1], pix[off+2], pix[off+3]
}

func TestEditGridColorsApplyThemePalette(t *testing.T) {
	mochaCfg := apptheme.DefaultConfig()
	mochaCfg.Preset = "catppuccin-mocha"
	mochaRes := mochaCfg.Resolve(apptheme.ComponentGlobal)
	mochaGrid := editGridColorsFromResolved(mochaRes, false)

	forestCfg := apptheme.DefaultConfig()
	forestCfg.Preset = "everforest-dusk"
	forestRes := forestCfg.Resolve(apptheme.ComponentGlobal)
	forestGrid := editGridColorsFromResolved(forestRes, false)

	lightCfg := apptheme.DefaultConfig()
	lightCfg.Preset = "alabaster-mist"
	lightRes := lightCfg.Resolve(apptheme.ComponentGlobal)
	lightGrid := editGridColorsFromResolved(lightRes, false)

	// Crosshairs, borders, and guides must directly carry each theme's Accent/Weekend hues.
	if mochaGrid.crosshair.R != mochaRes.Palette.Accent.R || mochaGrid.crosshair.G != mochaRes.Palette.Accent.G || mochaGrid.crosshair.B != mochaRes.Palette.Accent.B {
		t.Fatalf("mocha crosshair RGB = %v, want accent %v", mochaGrid.crosshair, mochaRes.Palette.Accent)
	}
	if mochaGrid.neighborGuide.R != mochaRes.Palette.Weekend.R || mochaGrid.neighborGuide.G != mochaRes.Palette.Weekend.G || mochaGrid.neighborGuide.B != mochaRes.Palette.Weekend.B {
		t.Fatalf("mocha neighborGuide RGB = %v, want weekend %v", mochaGrid.neighborGuide, mochaRes.Palette.Weekend)
	}
	if mochaGrid.crosshair == forestGrid.crosshair || mochaGrid.minorLine == forestGrid.minorLine {
		t.Fatalf("distinct dark presets should produce distinct grid colors: mocha=%+v forest=%+v", mochaGrid, forestGrid)
	}
	if mochaGrid.scrim == lightGrid.scrim || mochaGrid.crosshair == lightGrid.crosshair {
		t.Fatalf("light preset should differ from dark preset: mocha=%+v light=%+v", mochaGrid, lightGrid)
	}

	// Custom global Accent override propagates immediately to grid accents.
	customCfg := mochaCfg.Clone()
	customCfg.GlobalColors.Accent = "#12AB34"
	customGrid := editGridColorsFromResolved(customCfg.Resolve(apptheme.ComponentGlobal), false)
	wantAccent := color.NRGBA{R: 0x12, G: 0xAB, B: 0x34, A: customGrid.crosshair.A}
	if customGrid.crosshair != wantAccent {
		t.Fatalf("custom accent crosshair = %v, want %v", customGrid.crosshair, wantAccent)
	}
	if customGrid.gridGuide.R != 0x12 || customGrid.gridGuide.G != 0xAB || customGrid.gridGuide.B != 0x34 {
		t.Fatalf("custom accent gridGuide = %v, want #12AB34", customGrid.gridGuide)
	}

	// High contrast mode marks highContrast and uses high-visibility alphas.
	hcGrid := editGridColorsFromResolved(mochaRes, true)
	if !hcGrid.highContrast || hcGrid.crosshair.A < 200 || hcGrid.minorLine.A < 100 {
		t.Fatalf("unexpected high contrast grid colors: %+v", hcGrid)
	}
}

func TestRenderEditGridBaseAndSnapOverlayPremultipliedBGRA(t *testing.T) {
	for _, preset := range []string{"catppuccin-mocha", "alabaster-mist"} {
		cfg := apptheme.DefaultConfig()
		cfg.Preset = preset
		cfg.SetCornerRadius(12)
		colors := editGridColorsFromResolved(cfg.Resolve(apptheme.ComponentGlobal), false)

		w, h := 320, 240
		dpi := int32(96)
		step := int(editGridStepPx(dpi))
		major := step * widgetGridMajorEvery
		pix := make([]byte, w*h*4)

		renderEditGridBase(pix, w, h, dpi, colors)
		assertPremultipliedBGRA(t, pix)

		// Interior cell background uses scrim alpha; minor line > scrim; major line > minor; crosshair > major.
		_, _, _, scrimA := bgraAt(pix, w, step/2, step/2)
		_, _, _, minorA := bgraAt(pix, w, step, step/2)
		_, _, _, majorA := bgraAt(pix, w, major, step/2)
		_, _, _, crossA := bgraAt(pix, w, major, major)
		_, _, _, cornerA := bgraAt(pix, w, 0, 0)

		if scrimA != colors.scrim.A {
			t.Fatalf("%s: scrim alpha = %d, want %d", preset, scrimA, colors.scrim.A)
		}
		if !(scrimA < minorA && minorA < majorA && majorA < crossA) {
			t.Fatalf("%s: expected strictly increasing alpha hierarchy scrim(%d) < minor(%d) < major(%d) < crosshair(%d)",
				preset, scrimA, minorA, majorA, crossA)
		}
		if cornerA < colors.cornerBracket.A {
			t.Fatalf("%s: corner bracket alpha = %d, want >= %d", preset, cornerA, colors.cornerBracket.A)
		}

		work := rect{100, 50, 100 + int32(w), 50 + int32(h)}
		left, top := major, step*2
		guides := []snapGuideLine{
			{vertical: true, pos: work.Left + int32(left), spanStart: work.Top + int32(top), spanEnd: work.Top + 140, kind: snapGuideNeighbor},
			{pos: work.Top + int32(top), spanStart: work.Left + int32(left), spanEnd: work.Left + 216, kind: snapGuideGrid},
		}
		_, _, _, beforeNeighbor := bgraAt(pix, w, left, top+8)
		_, _, _, beforeGrid := bgraAt(pix, w, left+8, top)
		before := append([]byte(nil), pix...)
		renderEditGridSnapOverlay(pix, w, h, work, dpi, colors, guides)
		assertPremultipliedBGRA(t, pix)

		_, _, _, afterNeighbor := bgraAt(pix, w, left, top+8)
		_, _, _, afterGrid := bgraAt(pix, w, left+8, top)
		if afterNeighbor <= beforeNeighbor || afterGrid <= beforeGrid {
			t.Fatalf("%s: active guides did not brighten both aligned lines", preset)
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if x == left || y == top {
					continue
				}
				off := (y*w + x) * 4
				if [4]byte(pix[off:]) != [4]byte(before[off:]) {
					t.Fatalf("%s: overlay affected a pixel outside the guide lines at (%d,%d)", preset, x, y)
				}
			}
		}
	}
}

func TestSnapWidgetEditRectGridNeighborAndEdges(t *testing.T) {
	// Secondary monitor with negative X origin at 125% DPI (120 DPI -> 24dp = 30px, 10dp gap = 12px).
	work := rect{-1200, 0, 0, 900}
	dpi := int32(120)
	step := editGridStepPx(dpi)
	if step != 30 {
		t.Fatalf("editGridStepPx(120) = %d, want 30", step)
	}

	// 1. Free region snaps cleanly onto nearest 30px grid intersection.
	raw := rect{-1200 + 82, 103, -1200 + 82 + 300, 103 + 210}
	got := snapWidgetEditRect(work, nil, raw, dpi, false)
	want := rect{-1200 + 90, 90, -1200 + 390, 300}
	if got.rect != want || !got.snappedX || !got.snappedY {
		t.Fatalf("grid move snap = %+v, want %+v", got, want)
	}
	if len(got.guides) != 2 || got.guides[0].kind != snapGuideGrid || got.guides[1].kind != snapGuideGrid {
		t.Fatalf("expected 2 grid guides, got %+v", got.guides)
	}

	// 2. Magnetic neighbor gap alignment overrides a farther grid line.
	neighbor := rect{-1200 + 90, 90, -1200 + 390, 300} // Right = -810, Right+gap(12) = -798
	nearGap := rect{-795, 93, -495, 303}               // 3px from -798 (gap), 15px from -810/-780 grid
	gotGap := snapWidgetEditRect(work, []rect{neighbor}, nearGap, dpi, false)
	wantGap := rect{-798, 90, -498, 300}
	if gotGap.rect != wantGap {
		t.Fatalf("neighbor gap snap = %+v, want %+v", gotGap.rect, wantGap)
	}
	if len(gotGap.guides) != 2 || gotGap.guides[0].kind != snapGuideNeighbor || gotGap.guides[0].pos != wantGap.Left {
		t.Fatalf("expected vertical neighbor guide, got %+v", gotGap.guides)
	}

	// 3. Work-area right edge snapping docks right edge cleanly even when width isn't a grid multiple.
	nearRight := rect{-315, 118, -5, 328} // Right = -5, 5px from work.Right(0)
	gotEdge := snapWidgetEditRect(work, nil, nearRight, dpi, false)
	if gotEdge.rect.Right != work.Right || gotEdge.rect.Top != 120 {
		t.Fatalf("work-area right edge snap = %+v, want Right=%d Top=120", gotEdge.rect, work.Right)
	}
	if gotEdge.guides[0].kind != snapGuideEdge || gotEdge.guides[0].pos != work.Right {
		t.Fatalf("expected right edge guide, got %+v", gotEdge.guides)
	}

	// 4. Resizing snaps Right and Bottom to grid lines and neighbor edges.
	rawResize := rect{-1200 + 90, 90, -1200 + 90 + 308, 90 + 235} // Right = -802 -> grid -810; Bottom = 325 -> grid 330
	gotResize := snapWidgetEditRect(work, nil, rawResize, dpi, true)
	if gotResize.rect != (rect{-1200 + 90, 90, -1200 + 390, 330}) {
		t.Fatalf("resize grid snap = %+v", gotResize.rect)
	}
}

func TestWidgetEditDragDeadzoneAndAltBypass(t *testing.T) {
	work := rect{0, 0, 1920, 1040}
	u := UI{
		editing:  true,
		monitors: []desktopMonitor{{dpi: 96, info: monitorInfo{Monitor: work, Work: work}}},
	}
	w := widgetWindow{
		dragStart:  rect{10, 10, 340, 290},
		mouseStart: point{30, 20},
		dragDPI:    96,
	}

	// Small 2px jitter stays inside the 4dp deadzone so clicks/double-clicks don't jump the widget.
	res := u.widgetEditDragResult(&w, point{32, 22}, true)
	if res.rect != w.dragStart || w.dragMoved {
		t.Fatalf("jitter within deadzone moved widget: res=%+v dragMoved=%t", res, w.dragMoved)
	}

	// Once pointer exceeds 4dp deadzone, live grid snapping engages.
	res = u.widgetEditDragResult(&w, point{46, 36}, true) // raw Left=26 -> snaps to 24, Top=26 -> snaps to 24
	if !w.dragMoved || res.rect != (rect{24, 24, 354, 304}) || !res.snappedX || !res.snappedY {
		t.Fatalf("live edit snap = %+v (dragMoved=%t), want {24 24 354 304}", res, w.dragMoved)
	}

	// Holding Alt (snapEnabled=false) tracks raw pixels smoothly with no guides.
	free := u.widgetEditDragResult(&w, point{47, 39}, false)
	if free.rect != (rect{27, 29, 357, 309}) || free.snappedX || free.snappedY || len(free.guides) != 0 {
		t.Fatalf("Alt free drag = %+v, want unsnapped {27 29 357 309}", free)
	}

	// Resize min-width clamping drops overridden snap guide cleanly.
	w.dragStart = rect{10, 10, 232, 162}
	w.mouseStart = point{232, 162}
	clamped := u.widgetEditResizeResult(&w, point{230, 160}, true)
	// minW=220 -> raw Right=230, nearest grid line is 216 (< 230) which clamps back to 230.
	if clamped.rect.width() < 220 || clamped.rect.height() < 150 {
		t.Fatalf("resize violated minimum bounds: %+v", clamped.rect)
	}
	if clamped.rect.Right == 230 && clamped.snappedX {
		t.Fatalf("clamped X axis should not report stale snap guide: %+v", clamped)
	}
}

func TestEditSnappingUsesVisibleGlassCard(t *testing.T) {
	work := rect{0, 0, 1920, 1040}
	const dpi = 120
	u := UI{editing: true, monitors: []desktopMonitor{{dpi: dpi, info: monitorInfo{Monitor: work, Work: work}}}}
	colors := gioui.WidgetColors{Translucent: true, GlassStyle: apptheme.GlassSmoked, Opacity: 70}
	w := widgetWindow{
		dragStart:  rect{127, 88, 537, 478},
		mouseStart: point{155, 105},
		dragDPI:    dpi,
		layeredOK:  true,
	}
	w.frame.key.colors = colors

	moved := u.widgetEditDragResult(&w, point{171, 124}, true)
	if moved.rect != (rect{143, 118, 553, 508}) || len(moved.guides) != 2 || moved.guides[0].pos != 150 || moved.guides[1].pos != 120 {
		t.Fatalf("125%% glass move should align visible left/top at (150,120): %+v", moved)
	}

	w.mouseStart = point{520, 456}
	resized := u.widgetEditResizeResult(&w, point{543, 471}, true)
	if resized.rect != (rect{127, 88, 547, 495}) || len(resized.guides) != 2 || resized.guides[0].pos != 540 || resized.guides[1].pos != 480 {
		t.Fatalf("125%% glass resize should align visible right/bottom at (540,480): %+v", resized)
	}
	stationary := u.widgetEditResizeResult(&w, w.mouseStart, true)
	if stationary.rect != w.dragStart || len(stationary.guides) != 0 {
		t.Fatalf("stationary resize must preserve the original window bounds: %+v", stationary)
	}

	// The shadow can extend beyond the work area when the glass is flush with it.
	flush := rect{-7, -2, 403, 388}
	if got := clampWidgetCard(flush, work, dpi, colors); got != flush {
		t.Fatalf("clamping moved a card already flush with the top-left work area: %+v", got)
	}
	for _, px := range []int32{-7, -2, 143, 118, 410, 390} {
		if got := scale(nearestLayoutDIP(px, dpi), dpi); got != px {
			t.Fatalf("125%% persisted pixel %d restores at %d", px, got)
		}
	}
}

func TestEditGridZOrderBelowWidgets(t *testing.T) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)

	newWindow := func() uintptr {
		t.Helper()
		h, err := window("STATIC", "", wsExToolWindow|wsExNoActivate, wsPopup|wsVisible,
			rect{-32000, -32000, -31999, -31999}, 0, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { destroyWindow.Call(h) })
		return h
	}

	u := New(Callbacks{})
	u.editing = true
	pinned := &widgetWindow{hwnd: newWindow()}
	pinned.model.Layout.AlwaysOnTop = true
	unpinned := &widgetWindow{hwnd: newWindow()}
	u.widgets["pinned"], u.widgets["unpinned"] = pinned, unpinned
	u.widgetByWindow[pinned.hwnd], u.widgetByWindow[unpinned.hwnd] = pinned, unpinned

	gridOv := &editGridMonitor{id: "mon-0", hwnd: newWindow(), visible: true}
	u.editGrid.overlays = []*editGridMonitor{gridOv}
	u.editGrid.byWindow = map[uintptr]*editGridMonitor{gridOv.hwnd: gridOv}

	app, menu := newWindow(), newWindow()
	if ok, _, err := setWindowPos.Call(menu, hwndTopmost, 0, 0, 0, 0, zFlags); ok == 0 {
		t.Fatal(err)
	}

	checkOrder := func(above, below uintptr, desc string) {
		t.Helper()
		if !visibleWindowAbove(above, below) {
			t.Fatalf("%s: window %#x should be above %#x", desc, above, below)
		}
	}

	// Normal desktop: menu > pinned > app > unpinned > grid; grid must not be topmost.
	u.desktopShown = false
	if !u.applyDesktopOrder(menu) {
		t.Fatal("applyDesktopOrder(normal) failed")
	}
	if isTopmost(gridOv.hwnd) {
		t.Fatal("edit grid should not be topmost in normal desktop mode")
	}
	checkOrder(menu, pinned.hwnd, "normal: menu > pinned")
	checkOrder(pinned.hwnd, app, "normal: pinned > app")
	checkOrder(app, unpinned.hwnd, "normal: app > unpinned")
	checkOrder(unpinned.hwnd, gridOv.hwnd, "normal: unpinned > grid")

	// Show Desktop (Win+D): menu > pinned > unpinned > grid > app; grid is topmost above desktop.
	for _, h := range []uintptr{app, menu} {
		if ok, _, err := setWindowPos.Call(h, hwndTopmost, 0, 0, 0, 0, zFlags); ok == 0 {
			t.Fatal(err)
		}
	}
	u.desktopShown = true
	if !u.applyDesktopOrder(menu) {
		t.Fatal("applyDesktopOrder(shown) failed")
	}
	if !isTopmost(gridOv.hwnd) {
		t.Fatal("edit grid should be topmost when desktop is raised")
	}
	checkOrder(menu, pinned.hwnd, "shown: menu > pinned")
	checkOrder(pinned.hwnd, unpinned.hwnd, "shown: pinned > unpinned")
	checkOrder(unpinned.hwnd, gridOv.hwnd, "shown: unpinned > grid")
	checkOrder(gridOv.hwnd, app, "shown: grid > desktop")
	if anchor, inOrder := u.widgetTopmostOrder(app); anchor != menu || !inOrder {
		t.Fatalf("expected settled edit-grid order below menu, got anchor=%#x inOrder=%t", anchor, inOrder)
	}

	// If grid accidentally rises above a widget, widgetTopmostOrder flags it out of order.
	setWindowPos.Call(gridOv.hwnd, menu, 0, 0, 0, 0, zFlags)
	if _, inOrder := u.widgetTopmostOrder(app); inOrder {
		t.Fatal("grid placed above widgets should be detected as out of order")
	}
	if !u.applyDesktopOrder(menu) {
		t.Fatal("applyDesktopOrder repair failed")
	}
	checkOrder(unpinned.hwnd, gridOv.hwnd, "repaired: unpinned > grid")

	// Returning to normal desktop demotes grid back below unpinned widgets and clears topmost.
	if ok, _, err := setWindowPos.Call(app, hwndNotTopmost, 0, 0, 0, 0, zFlags); ok == 0 {
		t.Fatal(err)
	}
	u.desktopShown = false
	if !u.applyDesktopOrder(menu) {
		t.Fatal("applyDesktopOrder(back to normal) failed")
	}
	if isTopmost(gridOv.hwnd) {
		t.Fatal("edit grid should lose topmost after leaving Show Desktop")
	}
	checkOrder(unpinned.hwnd, gridOv.hwnd, "back to normal: unpinned > grid")
}
