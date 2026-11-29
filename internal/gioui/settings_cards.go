package gioui

import (
	"fmt"
	"image"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"quailcrate/internal/theme"
)

// cardsRow is one line of the cards page: a source header, or the slice of that
// source's cards that fits the current width.
type cardsRow struct {
	source int
	header bool
	first  int
	count  int
}

const (
	cardsHeadHeight  = 46
	cardsGroupHeight = 32
	cardsTileGap     = 12
	cardsTileHeight  = 200
	cardsPreviewH    = 128
	cardsMinTileW    = 208
)

// cards lists every desktop card the enabled plugins declare, grouped by the
// plugin it comes from and laid out as a grid of card tiles. Pressing a tile
// starts a drag the host finishes on the desktop.
func (f settingsFrame) cards(gtx layout.Context) int {
	p, w, h := gtx.Dp, gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	gap := p(cardsTileGap)
	inner := w - p(4)
	cols := max(1, (inner+gap)/(p(cardsMinTileW)+gap))
	tileW := max(p(cardsMinTileW), (inner-gap*(cols-1))/cols)

	var rows []cardsRow
	for i, source := range f.model.Widgets {
		if len(source.Widgets) == 0 {
			continue
		}
		rows = append(rows, cardsRow{source: i, header: true})
		for first := 0; first < len(source.Widgets); first += cols {
			rows = append(rows, cardsRow{source: i, first: first, count: min(cols, len(source.Widgets)-first)})
		}
	}
	if len(rows) == 0 {
		cardH := min(h, p(156))
		f.box(gtx, image.Rect(0, 0, w, cardH), 12, f.p.Surface)
		f.label(gtx, image.Rect(p(18), p(24), w-p(18), p(54)), f.heading("暂无桌面卡片", "No desktop cards"), 15, font.SemiBold, f.p.Text, layout.Center)
		f.label(gtx, image.Rect(p(18), p(56), w-p(18), p(82)), f.tr("启用提供桌面卡片的插件后，就可以把卡片拖到桌面。", "Enable plugins that provide desktop cards to drag them onto the desktop."), 12.5, font.Normal, f.p.Secondary, layout.Center)
		return cardH
	}

	headH, groupH, tileH := p(cardsHeadHeight), p(cardsGroupHeight), p(cardsTileHeight)
	contentH := 0
	for _, row := range rows {
		if row.header {
			contentH += groupH
			continue
		}
		contentH += tileH
	}
	boxBottom := min(h, headH+contentH+p(8))
	f.box(gtx, image.Rect(0, 0, w, boxBottom), 12, f.p.Surface)
	f.label(gtx, image.Rect(p(18), p(8), w-p(18), headH), f.heading("全部卡片", "All cards"), 15, font.SemiBold, f.p.Text, layout.W)
	settingsArea(gtx, image.Rect(p(2), headH, w-p(2), boxBottom-p(2)), func(gtx layout.Context) {
		f.list(gtx, &f.cardsList, len(rows), func(gtx layout.Context, index int) layout.Dimensions {
			row := rows[index]
			source := f.model.Widgets[row.source]
			if row.header {
				f.cardsSourceHeader(gtx, source)
				return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, groupH)}
			}
			for i := 0; i < row.count; i++ {
				x := p(2) + i*(tileW+gap)
				f.cardsTile(gtx, source, source.Widgets[row.first+i], image.Rect(x, p(6), x+tileW, p(6)+tileH-p(12)))
			}
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, tileH)}
		})
	})
	return boxBottom
}

// cardsSourceHeader names the plugin a group of cards comes from.
func (f settingsFrame) cardsSourceHeader(gtx layout.Context, source SettingsWidgetSource) {
	p, w := gtx.Dp, gtx.Constraints.Max.X
	h := p(cardsGroupHeight)
	icon := source.Icon
	if icon == "" {
		icon = "code"
	}
	settingsIcon(gtx, image.Rect(p(18), (h-p(14))/2, p(18)+p(14), (h+p(14))/2), icon, f.p.Accent)
	f.label(gtx, image.Rect(p(40), 0, w-p(12), h), source.Name, 12.5, font.SemiBold, f.p.Secondary, layout.W)
}

// cardsTile draws one draggable card: its real preview above the name and size.
// The press that starts a drag is handed to the host, which places a new widget
// where the pointer is released.
func (f settingsFrame) cardsTile(gtx layout.Context, source SettingsWidgetSource, def SettingsWidget, r image.Rectangle) {
	p := gtx.Dp
	key := source.PluginID + "\n" + def.Type
	b := f.cardButtons[key]
	if b == nil {
		b = new(widget.Clickable)
		f.cardButtons[key] = b
	}
	detail := f.tr("拖到桌面", "Drag to desktop")
	if def.Width > 0 && def.Height > 0 {
		detail = fmt.Sprintf("%d × %d", def.Width, def.Height)
	}
	if def.Instances > 0 {
		detail += fmt.Sprintf(f.tr(" · 桌面 %d", " · %d on desktop"), def.Instances)
	}
	f.button(gtx, r, b, def.Title+" · "+source.Name, func(gtx layout.Context) {
		bg, border, ink := f.p.Background, theme.WithAlpha(f.p.Line, 200), f.p.Text
		if b.Pressed() {
			bg, border, ink = f.p.Selected, theme.WithAlpha(f.p.Accent, 225), f.p.Accent
		} else if b.Hovered() {
			bg, border = f.p.Hover, theme.WithAlpha(f.p.Accent, 140)
		}
		settingsFill(gtx, settingsBounds(gtx), f.radius(10), bg)
		settingsStroke(gtx, settingsBounds(gtx), f.radius(10), 1, border)
		bw := gtx.Constraints.Max.X
		f.cardsPreview(gtx, image.Rect(p(10), p(10), bw-p(10), p(10)+p(cardsPreviewH)), source.Colors, def)
		f.label(gtx, image.Rect(p(12), p(10)+p(cardsPreviewH)+p(6), bw-p(12), p(10)+p(cardsPreviewH)+p(26)), def.Title, 13, font.SemiBold, ink, layout.W)
		f.label(gtx, image.Rect(p(12), p(10)+p(cardsPreviewH)+p(26), bw-p(12), p(10)+p(cardsPreviewH)+p(44)), detail, 10.5, font.Normal, f.p.Secondary, layout.W)
	})
	pressed := b.Pressed()
	if pressed && !f.cardPressed[key] {
		f.emit(SettingsAction{Kind: DragWidget, PluginID: source.PluginID, CommandID: def.Type, Value: def.Title})
	}
	f.cardPressed[key] = pressed
}

// cardsPreview draws the card at its own size, scaled down to fit the slot.
func (f settingsFrame) cardsPreview(gtx layout.Context, r image.Rectangle, colors WidgetColors, def SettingsWidget) {
	settingsArea(gtx, r, func(gtx layout.Context) {
		if def.View == nil || def.Width <= 0 || def.Height <= 0 || f.theme.Shaper == nil {
			f.cardsPlaceholder(gtx, colors)
			return
		}
		// Fit by width and anchor to the top: a tall card shows its head instead
		// of shrinking to an unreadable sliver.
		scale := min(float32(r.Dx())/float32(def.Width), 1)
		if scale <= 0 {
			f.cardsPlaceholder(gtx, colors)
			return
		}
		tw, th := max(1, int(float32(def.Width)*scale)), max(1, int(float32(def.Height)*scale))
		y := 0
		if th < r.Dy() {
			y = (r.Dy() - th) / 2
		}
		offset := op.Offset(image.Pt((r.Dx()-tw)/2, y)).Push(gtx.Ops)
		defer offset.Pop()
		inner := gtx
		inner.Constraints = layout.Exact(image.Pt(tw, th))
		inner.Metric = unit.Metric{PxPerDp: scale, PxPerSp: scale}
		LayoutWidget(*def.View, WidgetOptions{
			DPI: max(1, int(96*scale)), Size: image.Pt(tw, th), Colors: colors,
		}, GioWidgetCanvas{
			Context: inner, Shaper: f.theme.Shaper,
			Typeface: f.typeface(), MonoTypeface: f.monoTypeface(),
		})
	})
}

// cardsPlaceholder stands in for a card that has no live instance to preview.
func (f settingsFrame) cardsPlaceholder(gtx layout.Context, colors WidgetColors) {
	w, h := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	if w <= 0 || h <= 0 {
		return
	}
	surface, border, ink := colors.Surface, colors.Border, colors.Secondary
	if surface.A == 0 {
		surface, border, ink = f.p.Surface, f.p.Line, f.p.Secondary
	}
	full := image.Rect(0, 0, w, h)
	barH := max(6, h/6)
	settingsFill(gtx, full, 6, theme.WithAlpha(surface, 210))
	settingsStroke(gtx, full, 6, 1, border)
	settingsFill(gtx, image.Rect(0, 0, w, barH), 6, theme.WithAlpha(ink, 40))
	for i, row := range []int{barH + h/6, barH + h/6 + h/5} {
		width := w - 16 - i*(w/4)
		settingsFill(gtx, image.Rect(8, row, 8+max(8, width), row+max(2, h/22)), 2, theme.WithAlpha(ink, 90))
	}
}
