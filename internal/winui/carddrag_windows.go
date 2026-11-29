package winui

import (
	"fmt"
	"image"
	"time"

	"quailcrate/internal/gioui"
	v1 "quailcrate/pluginapi/v1"
)

// cardDragState follows a settings card dragged out of the settings window. It
// floats the card's own view so the drop looks exactly like the result.
type cardDragState struct {
	pluginID, widgetType, title string
	view                        *v1.View
	width, height               int
	colors                      gioui.WidgetColors
	ghost                       dragGhostWindow
	done                        chan struct{}
}

// beginCardDrag starts tracking a card the settings page reported as pressed.
func (u *UI) beginCardDrag(a gioui.SettingsAction) {
	if u.cardDrag != nil || a.PluginID == "" || a.CommandID == "" {
		return
	}
	d := &cardDragState{
		pluginID: a.PluginID, widgetType: a.CommandID, title: a.Value,
		colors: u.widgetColorsFor(a.PluginID), done: make(chan struct{}),
	}
	for _, source := range u.widgetSources {
		if source.PluginID != a.PluginID {
			continue
		}
		for _, card := range source.Widgets {
			if card.Type == a.CommandID {
				d.view, d.width, d.height = card.View, card.Width, card.Height
			}
		}
	}
	u.cardDrag = d
	u.presentCardGhost(d, cursorPosition())
	go u.trackCardDrag(d)
}

// trackCardDrag samples the pointer off the UI thread; every touch of Win32
// window state is posted back to it.
func (u *UI) trackCardDrag(d *cardDragState) {
	defer close(d.done)
	ticker := time.NewTicker(24 * time.Millisecond)
	defer ticker.Stop()
	last := cursorPosition()
	for {
		select {
		case <-u.stopCh:
			u.post(func() { u.finishCardDrag(d, point{}, false) })
			return
		case <-ticker.C:
		}
		pt := cursorPosition()
		if !buttonDown() {
			u.post(func() { u.finishCardDrag(d, pt, true) })
			return
		}
		if pt != last {
			last = pt
			u.post(func() { u.presentCardGhost(d, pt) })
		}
	}
}

// presentCardGhost floats the widget this card would create, at its real size
// and anchored where it would land, faded so the desktop stays visible.
func (u *UI) presentCardGhost(d *cardDragState, pt point) {
	if u.cardDrag != d {
		return
	}
	dpi := int(desktopMonitorAt(pt).dpi)
	if dpi < 96 {
		dpi = 96
	}
	if d.view == nil || d.width <= 0 || d.height <= 0 {
		u.presentLabelledCard(d, pt, dpi)
		return
	}
	size := image.Pt(int(scale(int32(d.width), int32(dpi))), int(scale(int32(d.height), int32(dpi))))
	if size.X < 1 || size.Y < 1 {
		u.presentLabelledCard(d, pt, dpi)
		return
	}
	key := fmt.Sprintf("card|%s|%s|%d|%d|%d", d.pluginID, d.widgetType, dpi, size.X, size.Y)
	ok := u.presentWidgetGhost(&d.ghost, key, size, pt, func(frame *widgetFrame) error {
		return u.widgetRenderer.render(*d.view, u.locale, gioui.WidgetOptions{
			DPI: dpi, Size: size, Colors: d.colors,
		}, frame)
	})
	if !ok {
		u.presentLabelledCard(d, pt, dpi)
	}
}

// presentLabelledCard is the fallback preview when a plugin gives no view.
func (u *UI) presentLabelledCard(d *cardDragState, pt point, dpi int) {
	u.presentGhost(&d.ghost, gioui.DragGhostOptions{
		DPI: dpi, Locale: u.locale, Colors: d.colors,
		Item: v1.Item{ID: d.widgetType, Text: d.title},
	}, pt, u.label("放到桌面", "Drop on desktop"))
}

// presentWidgetGhost draws a live widget view into the floating window. Its
// top-left sits on the pointer, which is where the created widget lands.
func (u *UI) presentWidgetGhost(gh *dragGhostWindow, key string, size image.Point, pt point, render func(*widgetFrame) error) bool {
	if gh.hwnd == 0 {
		ex := uintptr(wsExToolWindow | wsExTopmost | wsExLayered | wsExTransparent | wsExNoActivate)
		h, err := window(chromeClass, "", ex, wsPopup, rect{Right: int32(size.X), Bottom: int32(size.Y)}, 0, 0, u.module)
		if err != nil {
			return false
		}
		gh.hwnd = h
	}
	if gh.key != key || gh.size != size {
		if err := render(&gh.frame); err != nil {
			return false
		}
		fadeGhostFrame(gh.frame.image, 205)
		if !presentLayeredBitmap(gh.hwnd, &gh.frame) {
			return false
		}
		gh.key, gh.size = key, size
	} else if gh.visible {
		// Already rendered for this card: only the position changes.
	}
	x, y := pt.X, pt.Y
	if work := desktopMonitorAt(pt).info.Monitor; work.width() > 0 && work.height() > 0 {
		x = max(work.Left, min(x, work.Right-int32(size.X)))
		y = max(work.Top, min(y, work.Bottom-int32(size.Y)))
	}
	setWindowPos.Call(gh.hwnd, hwndTopmost, coord(x), coord(y), 0, 0, uintptr(swpNoSize|swpNoActivate|swpNoOwnerZOrder))
	if !gh.visible {
		showWindow.Call(gh.hwnd, swShowNoActivate)
		gh.visible = true
	}
	return true
}

// fadeGhostFrame scales premultiplied RGBA by alpha so the dragged card reads as
// a floating preview rather than a second live widget.
func fadeGhostFrame(img *image.RGBA, alpha uint8) {
	if img == nil || alpha >= 255 {
		return
	}
	for i := 0; i+3 < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(int(img.Pix[i]) * int(alpha) / 255)
		img.Pix[i+1] = uint8(int(img.Pix[i+1]) * int(alpha) / 255)
		img.Pix[i+2] = uint8(int(img.Pix[i+2]) * int(alpha) / 255)
		img.Pix[i+3] = uint8(int(img.Pix[i+3]) * int(alpha) / 255)
	}
}

// finishCardDrag creates the widget at the release point unless the pointer
// never left the settings window.
func (u *UI) finishCardDrag(d *cardDragState, pt point, released bool) {
	if u.cardDrag != d {
		return
	}
	u.cardDrag = nil
	u.hideGhost(&d.ghost)
	if !released {
		return
	}
	if s := u.gioSettings; s != nil {
		if h := s.hwnd.Load(); h != 0 && windowRect(h).contains(pt) {
			return
		}
	}
	mon := desktopMonitorAt(pt)
	work := mon.info.Work
	if work.width() <= 0 || work.height() <= 0 || u.cb.AddWidget == nil {
		return
	}
	u.cb.AddWidget(d.pluginID, d.widgetType, mon.id,
		int(unscale(pt.X-work.Left, mon.dpi)), int(unscale(pt.Y-work.Top, mon.dpi)))
}

// buttonDown reports whether the primary mouse button is held, including while
// the pointer is outside every QuailCrate window.
func buttonDown() bool {
	down, _, _ := getAsyncKeyState.Call(0x01) // VK_LBUTTON
	return down&0x8000 != 0
}
