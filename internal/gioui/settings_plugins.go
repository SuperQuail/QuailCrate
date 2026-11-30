package gioui

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"quailcrate/internal/theme"
)

type pluginListEntryKind uint8

const (
	pluginEntryRow pluginListEntryKind = iota
	pluginEntryCompactToolbar
	pluginEntryBanner
	pluginEntryGroupHeader
	pluginEntryEmpty
)

type pluginListEntry struct {
	kind         pluginListEntryKind
	title        string
	rightNote    string
	topGap       int
	pluginIndex  int
	firstInGroup bool
	lastInGroup  bool
}

func (f settingsFrame) isPluginsHeaderWide(innerW int, gtx layout.Context) bool {
	return innerW >= gtx.Dp(540)
}

func (f settingsFrame) isPluginsCompact(gtx layout.Context) bool {
	return gtx.Constraints.Max.X < gtx.Dp(480)
}

func (f settingsFrame) list(gtx layout.Context, list *widget.List, count int, element layout.ListElement) {
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NamePageUp}, key.Filter{Name: key.NamePageDown})
		if !ok {
			break
		}
		if k, ok := ev.(key.Event); ok && k.State == key.Press {
			step := float32(max(1, list.Position.Count-1))
			if k.Name == key.NamePageUp {
				step = -step
			}
			list.ScrollBy(step)
		}
	}
	style := material.List(f.theme, list)
	style.AnchorStrategy = material.Overlay
	style.Indicator.MinorWidth = 5
	style.Indicator.CornerRadius = 3
	style.Indicator.Color = theme.WithAlpha(f.p.Secondary, 115)
	style.Indicator.HoverColor = theme.WithAlpha(f.p.Secondary, 195)
	style.Track.MinorPadding = 3
	style.Track.MajorPadding = 6
	style.Layout(gtx, count, element)
}

func (f settingsFrame) handlePluginToolbarInput(gtx layout.Context) {
	install := f.model.PluginInstall
	if f.rescan.Clicked(gtx) {
		f.emit(SettingsAction{Kind: Rescan})
	}
	if f.directory.Clicked(gtx) {
		f.emit(SettingsAction{Kind: OpenPluginDir})
	}
	showUpdateAll := install.UpdateCount > 0
	checkClicked := f.checkPluginUpdates.Clicked(gtx)
	updateAllClicked := f.updateAllPlugins.Clicked(gtx)
	if showUpdateAll {
		if updateAllClicked && !install.Busy {
			f.emit(SettingsAction{Kind: UpdateAllPlugins})
		}
	} else if checkClicked && !install.Busy && !install.CheckingUpdates {
		f.emit(SettingsAction{Kind: CheckPluginUpdates})
	}
	if f.installPlugin.Clicked(gtx) && !install.Busy {
		f.emit(SettingsAction{Kind: InstallPluginFromGitHub})
	}
	// Process permission drawer toggles before measuring row heights so the
	// expanded drawer never overlaps subsequent rows on the click frame.
	for _, plugin := range f.model.Plugins {
		if btns := f.pluginButtons[plugin.ID]; btns != nil && len(plugin.RequestedPermissions) > 0 && btns.permToggle.Clicked(gtx) {
			if f.expandedPluginPerms == plugin.ID {
				f.expandedPluginPerms = ""
			} else {
				f.expandedPluginPerms = plugin.ID
			}
		}
	}
}

func (f settingsFrame) pluginActionSpecs(gtx layout.Context) (
	actionClk *widget.Clickable, actionLabel string, actionPrimary, actionDisabled bool, actionWidth int,
	installTitle, installDesc string, installPrimary, installDisabled, showPlus bool, installWidth int,
) {
	p := gtx.Dp
	install := f.model.PluginInstall
	zh := strings.HasPrefix(f.model.Locale, "zh")
	showUpdateAll := install.UpdateCount > 0

	actionWidth = p(90)
	if !zh {
		actionWidth = p(116)
	}
	if showUpdateAll {
		actionClk = &f.updateAllPlugins
		actionLabel = fmt.Sprintf(f.tr("全部更新 (%d)", "Update all (%d)"), install.UpdateCount)
		if install.Busy && install.Updating {
			actionLabel = f.tr("正在更新…", "Updating…")
		}
		actionPrimary = true
		actionDisabled = install.Busy
		actionWidth = p(110)
		if !zh {
			actionWidth = p(124)
		}
	} else {
		actionClk = &f.checkPluginUpdates
		actionLabel = f.tr("检查更新", "Check updates")
		if install.CheckingUpdates {
			actionLabel = f.tr("检查中…", "Checking…")
		}
		actionPrimary = false
		actionDisabled = install.Busy || install.CheckingUpdates
	}

	installDesc = f.tr("从 GitHub 安装…", "Install from GitHub…")
	installTitle = f.tr("从 GitHub 安装", "Install from GitHub")
	installBusy := install.Busy && !install.Uninstalling && !install.Updating
	if installBusy {
		installDesc = f.tr("正在安装…", "Installing…")
		installTitle = installDesc
	}
	installPrimary = !showUpdateAll
	installDisabled = install.Busy
	showPlus = !installBusy
	installWidth = p(144)
	if !zh {
		installWidth = p(168)
	}
	return
}

// pluginsHeaderActions renders global plugin actions aligned with the page title
// and returns the x limit available to the left-side title and subtitle.
func (f settingsFrame) pluginsHeaderActions(gtx layout.Context, pad, shift int) int {
	p, w := gtx.Dp, gtx.Constraints.Max.X
	innerW := max(0, w-2*pad)
	rescanDesc := f.tr("重新扫描", "Rescan")
	dirDesc := f.tr("打开插件目录", "Open plugins folder")

	midY := p(48) - shift
	btnH := p(32)
	btnY := midY - btnH/2
	right := w - pad

	if f.isPluginsHeaderWide(innerW, gtx) {
		actClk, actLabel, actPrimary, actDisabled, actW, instTitle, instDesc, instPrimary, instDisabled, showPlus, instW := f.pluginActionSpecs(gtx)

		instRect := image.Rect(right-instW, btnY, right, btnY+btnH)
		f.pluginInstallButton(gtx, instRect, &f.installPlugin, instTitle, instDesc, instPrimary, instDisabled, showPlus)
		right = instRect.Min.X - p(8)

		actRect := image.Rect(right-actW, btnY, right, btnY+btnH)
		f.textButtonWithDescription(gtx, actRect, actClk, actLabel, actLabel, actPrimary, actDisabled)
		right = actRect.Min.X - p(10)

		iconSize := p(32)
		dirRect := image.Rect(right-iconSize, btnY, right, btnY+iconSize)
		f.pluginIconButton(gtx, dirRect, &f.directory, "open-folder", dirDesc, false)
		right = dirRect.Min.X - p(6)

		rescanRect := image.Rect(right-iconSize, btnY, right, btnY+iconSize)
		f.pluginIconButton(gtx, rescanRect, &f.rescan, "refresh", rescanDesc, false)

		hoverHint := ""
		if f.rescan.Hovered() {
			hoverHint = rescanDesc
		} else if f.directory.Hovered() {
			hoverHint = dirDesc
		}
		if hoverHint != "" {
			hintTop := btnY + btnH + p(3)
			f.label(gtx, image.Rect(rescanRect.Min.X-p(24), hintTop, dirRect.Max.X+p(24), hintTop+p(16)), hoverHint, 11, font.Normal, f.p.Secondary, layout.Center)
		}
		return rescanRect.Min.X - p(16)
	}

	// On narrow windows, keep only the two compact icon utilities in the header;
	// the two primary text buttons render as a full-width strip above the cards.
	iconSize := p(30)
	iconY := midY - iconSize/2
	dirRect := image.Rect(right-iconSize, iconY, right, iconY+iconSize)
	rescanRect := image.Rect(dirRect.Min.X-p(6)-iconSize, iconY, dirRect.Min.X-p(6), iconY+iconSize)
	f.pluginIconButton(gtx, rescanRect, &f.rescan, "refresh", rescanDesc, false)
	f.pluginIconButton(gtx, dirRect, &f.directory, "open-folder", dirDesc, false)
	return rescanRect.Min.X - p(12)
}

// pluginsPage renders the full-page scrollable plugins view with flush window-edge scrollbar.
func (f settingsFrame) pluginsPage(gtx layout.Context) {
	pad := f.contentPadding(gtx)
	innerW := max(0, gtx.Constraints.Max.X-2*pad)
	needCompactToolbar := !f.isPluginsHeaderWide(innerW, gtx)
	f.pluginsBody(gtx, pad, needCompactToolbar)
}

// plugins preserves compatibility when embedded inside a multi-card custom settings section.
func (f settingsFrame) plugins(gtx layout.Context) int {
	needCompactToolbar := !f.isPluginsHeaderWide(gtx.Constraints.Max.X, gtx)
	return f.pluginsBody(gtx, 0, needCompactToolbar)
}

func (f settingsFrame) buildPluginEntries(gtx layout.Context, needCompactToolbar, hasBanner bool) []pluginListEntry {
	p := gtx.Dp
	var entries []pluginListEntry
	if needCompactToolbar {
		entries = append(entries, pluginListEntry{kind: pluginEntryCompactToolbar})
	}
	if hasBanner {
		entries = append(entries, pluginListEntry{kind: pluginEntryBanner})
	}
	if len(f.model.Plugins) == 0 {
		entries = append(entries, pluginListEntry{kind: pluginEntryEmpty})
		return entries
	}

	var installed, bundled []int
	installedRunning, bundledRunning := 0, 0
	for i, plugin := range f.model.Plugins {
		if plugin.Bundled {
			bundled = append(bundled, i)
			if plugin.State == "running" {
				bundledRunning++
			}
		} else {
			installed = append(installed, i)
			if plugin.State == "running" {
				installedRunning++
			}
		}
	}

	if len(installed) > 0 && len(bundled) > 0 {
		instRight := ""
		if installedRunning > 0 {
			instRight = fmt.Sprintf(f.tr("%d 运行中", "%d running"), installedRunning)
		}
		entries = append(entries, pluginListEntry{
			kind:      pluginEntryGroupHeader,
			title:     fmt.Sprintf(f.tr("已安装 · %d", "Installed · %d"), len(installed)),
			rightNote: instRight,
		})
		for j, idx := range installed {
			entries = append(entries, pluginListEntry{
				kind:         pluginEntryRow,
				pluginIndex:  idx,
				firstInGroup: j == 0,
				lastInGroup:  j == len(installed)-1,
			})
		}

		bundRight := fmt.Sprintf(f.tr("%d 运行中", "%d running"), bundledRunning)
		entries = append(entries, pluginListEntry{
			kind:      pluginEntryGroupHeader,
			title:     fmt.Sprintf(f.tr("内置组件 · %d", "Built-in · %d"), len(bundled)),
			rightNote: bundRight,
			topGap:    p(16),
		})
		for j, idx := range bundled {
			entries = append(entries, pluginListEntry{
				kind:         pluginEntryRow,
				pluginIndex:  idx,
				firstInGroup: j == 0,
				lastInGroup:  j == len(bundled)-1,
			})
		}
		return entries
	}

	for i := range f.model.Plugins {
		entries = append(entries, pluginListEntry{
			kind:         pluginEntryRow,
			pluginIndex:  i,
			firstInGroup: i == 0,
			lastInGroup:  i == len(f.model.Plugins)-1,
		})
	}
	return entries
}

func (f settingsFrame) pluginsBody(gtx layout.Context, pad int, needCompactToolbar bool) int {
	p, h := gtx.Dp, gtx.Constraints.Max.Y
	innerW := max(0, gtx.Constraints.Max.X-2*pad)
	install := f.model.PluginInstall

	var banner op.CallOp
	var bannerHeight int
	if install.Message != "" {
		bannerText := material.Label(f.theme, 12.5, install.Message)
		bannerText.Font.Typeface = f.typeface()
		bannerText.MaxLines = max(1, min(4, h/3/max(1, gtx.Sp(18))))
		bannerText.Color = f.p.Text
		if install.IsError {
			bannerText.Color = f.p.Warning
		}
		ctx := gtx
		ctx.Constraints = layout.Constraints{Max: image.Pt(max(0, innerW-p(44)), h)}
		record := op.Record(gtx.Ops)
		bannerHeight = bannerText.Layout(ctx).Size.Y + 2*p(10)
		banner = record.Stop()
	}

	entries := f.buildPluginEntries(gtx, needCompactToolbar, bannerHeight > 0)
	measureCtx := gtx
	measureCtx.Constraints.Max.X = innerW

	totalH := 0
	for i, entry := range entries {
		totalH += f.pluginEntryHeight(measureCtx, entry, bannerHeight, i == len(entries)-1)
	}

	renderItem := func(gtx layout.Context, index int) layout.Dimensions {
		entry := entries[index]
		isFinal := index == len(entries)-1
		itemH := f.pluginEntryHeight(gtx, entry, bannerHeight, isFinal)
		bottomPad := 0
		if isFinal {
			bottomPad = p(14)
		}
		contentH := itemH - bottomPad
		w := gtx.Constraints.Max.X

		switch entry.kind {
		case pluginEntryCompactToolbar:
			settingsArea(gtx, image.Rect(0, 0, w, contentH), f.pluginsCompactActionRow)
		case pluginEntryBanner:
			boxR := image.Rect(0, 0, w, contentH-p(10))
			bg := theme.Blend(f.p.Surface, f.p.Accent, 0.10)
			stroke := theme.WithAlpha(f.p.Accent, 95)
			dotInk := f.p.Accent
			if install.IsError {
				bg = f.p.WarningBg
				stroke = theme.WithAlpha(f.p.Warning, 120)
				dotInk = f.p.Warning
			}
			settingsFill(gtx, boxR, f.radius(10), bg)
			settingsStroke(gtx, boxR, f.radius(10), 1, stroke)
			midY := boxR.Dy() / 2
			settingsFill(gtx, image.Rect(p(16), midY-p(3), p(22), midY+p(3)), 3, dotInk)
			settingsArea(gtx, image.Rect(p(30), p(10), w-p(14), boxR.Max.Y-p(10)), func(gtx layout.Context) {
				banner.Add(gtx.Ops)
			})
		case pluginEntryGroupHeader:
			hdrRect := image.Rect(0, entry.topGap, w, contentH)
			f.pluginSectionLabel(gtx, hdrRect, entry.title, entry.rightNote)
		case pluginEntryEmpty:
			boxR := image.Rect(0, 0, w, contentH)
			f.box(gtx, boxR, 12, f.p.Surface)
			f.label(gtx, boxR, f.tr("尚未发现插件，可点击右上角从 GitHub 安装", "No plugins found — click Install from GitHub above"), 13.5, font.Normal, f.p.Secondary, layout.Center)
		case pluginEntryRow:
			plugin := f.model.Plugins[entry.pluginIndex]
			rowSize := image.Pt(w, contentH)
			rowCtx := gtx
			rowCtx.Constraints = layout.Exact(rowSize)
			f.pluginCardSlice(rowCtx, entry.firstInGroup, entry.lastInGroup)
			f.pluginRow(rowCtx, plugin, !entry.firstInGroup)
		}
		return layout.Dimensions{Size: image.Pt(w, itemH)}
	}

	f.list(gtx, &f.pluginsList, len(entries), func(gtx layout.Context, index int) layout.Dimensions {
		if pad > 0 {
			return f.paddedCard(gtx, pad, func(gtx layout.Context) layout.Dimensions {
				return renderItem(gtx, index)
			})
		}
		return renderItem(gtx, index)
	})
	return min(h, totalH)
}

func (f settingsFrame) pluginEntryHeight(gtx layout.Context, entry pluginListEntry, bannerHeight int, isFinal bool) int {
	p := gtx.Dp
	h := 0
	switch entry.kind {
	case pluginEntryCompactToolbar:
		h = p(42)
	case pluginEntryBanner:
		h = bannerHeight + p(10)
	case pluginEntryGroupHeader:
		h = entry.topGap + p(26)
	case pluginEntryEmpty:
		h = p(96)
	case pluginEntryRow:
		h = f.pluginHeight(gtx, f.model.Plugins[entry.pluginIndex])
	}
	if isFinal {
		h += p(14)
	}
	return h
}

func (f settingsFrame) pluginsCompactActionRow(gtx layout.Context) {
	p, w := gtx.Dp, gtx.Constraints.Max.X
	actClk, actLabel, actPrimary, actDisabled, actW, instTitle, instDesc, instPrimary, instDisabled, showPlus, instW := f.pluginActionSpecs(gtx)
	btnH := p(32)
	gap := p(8)
	usable := max(0, w-gap)
	w1 := usable * actW / max(1, actW+instW)
	w2 := usable - w1
	f.textButtonWithDescription(gtx, image.Rect(0, 0, w1, btnH), actClk, actLabel, actLabel, actPrimary, actDisabled)
	f.pluginInstallButton(gtx, image.Rect(w1+gap, 0, w1+gap+w2, btnH), &f.installPlugin, instTitle, instDesc, instPrimary, instDisabled, showPlus)
}

func (f settingsFrame) pluginSectionLabel(gtx layout.Context, r image.Rectangle, title, rightNote string) {
	p := gtx.Dp
	f.label(gtx, image.Rect(r.Min.X+p(4), r.Min.Y, r.Max.X-p(4), r.Max.Y-p(2)), title, 12.5, font.SemiBold, f.p.Secondary, layout.W)
	if rightNote != "" {
		f.label(gtx, image.Rect(r.Min.X+p(120), r.Min.Y, r.Max.X-p(4), r.Max.Y-p(2)), rightNote, 11.5, font.Medium, theme.WithAlpha(f.p.Secondary, 185), layout.E)
	}
}

// pluginCardSlice draws a seamless standalone rounded card when first && last,
// or top/middle/bottom rounded card segments for multi-row sections.
func (f settingsFrame) pluginCardSlice(gtx layout.Context, first, last bool) {
	w, h := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	if first && last {
		f.box(gtx, image.Rect(0, 0, w, h), 12, f.p.Surface)
		return
	}
	over := gtx.Dp(f.radius(12)) + gtx.Dp(6)
	defer clip.Rect(image.Rect(0, 0, w, h)).Push(gtx.Ops).Pop()
	switch {
	case first:
		f.box(gtx, image.Rect(0, 0, w, h+over), 12, f.p.Surface)
	case last:
		f.box(gtx, image.Rect(0, -over, w, h), 12, f.p.Surface)
	default:
		f.box(gtx, image.Rect(0, -over, w, h+over), 12, f.p.Surface)
	}
}

func (f settingsFrame) pluginInstallButton(gtx layout.Context, r image.Rectangle, b *widget.Clickable, title, description string, primary, disabled, showPlus bool) {
	p := gtx.Dp
	btnR := f.radius(7)
	drawContent := func(gtx layout.Context, ink color.NRGBA, weight font.Weight) {
		box := settingsBounds(gtx)
		if !showPlus || box.Dx() < p(104) {
			f.label(gtx, box, title, 12.5, weight, ink, layout.Center)
			return
		}
		layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle, Gap: p(5)}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					sz := p(13)
					icRect := image.Rect(0, 0, sz, sz)
					DrawIcon(gtx, icRect, "plus", ink)
					return layout.Dimensions{Size: image.Pt(sz, sz)}
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					lbl := material.Label(f.theme, 12.5, title)
					lbl.Color, lbl.Font.Typeface, lbl.Font.Weight, lbl.MaxLines = ink, f.typeface(), weight, 1
					return lbl.Layout(gtx)
				}),
			)
		})
	}
	if disabled {
		settingsArea(gtx, r, func(gtx layout.Context) {
			semantic.Button.Add(gtx.Ops)
			semantic.DescriptionOp(description).Add(gtx.Ops)
			semantic.EnabledOp(false).Add(gtx.Ops)
			box := settingsBounds(gtx)
			settingsFill(gtx, box, btnR, f.p.Background)
			settingsStroke(gtx, box, btnR, 1, f.p.Line)
			drawContent(gtx, theme.WithAlpha(f.p.Secondary, 120), font.Medium)
		})
		return
	}
	f.button(gtx, r, b, description, func(gtx layout.Context) {
		box := settingsBounds(gtx)
		if primary {
			bg := f.p.Accent
			if b.Hovered() {
				bg = theme.Blend(f.p.Accent, f.p.OnAccent, 0.12)
			}
			settingsFill(gtx, box, btnR, bg)
			drawContent(gtx, f.p.OnAccent, font.SemiBold)
			return
		}
		bg := f.p.Surface
		border := f.p.Line
		if b.Hovered() {
			bg = f.p.Hover
			border = theme.Blend(f.p.Line, f.p.Accent, 0.45)
		}
		settingsFill(gtx, box, btnR, bg)
		settingsStroke(gtx, box, btnR, 1, border)
		drawContent(gtx, f.p.Text, font.Medium)
	})
}

func (f settingsFrame) pluginIconButton(gtx layout.Context, r image.Rectangle, b *widget.Clickable, iconName, description string, disabled bool) {
	btnR := f.radius(7)
	ic := gtx.Dp(15)
	drawGlyph := func(gtx layout.Context, ink color.NRGBA) {
		box := settingsBounds(gtx)
		ir := image.Rect((box.Dx()-ic)/2, (box.Dy()-ic)/2, (box.Dx()+ic)/2, (box.Dy()+ic)/2)
		DrawIcon(gtx, ir, iconName, ink)
	}
	if disabled {
		settingsArea(gtx, r, func(gtx layout.Context) {
			semantic.Button.Add(gtx.Ops)
			semantic.DescriptionOp(description).Add(gtx.Ops)
			semantic.EnabledOp(false).Add(gtx.Ops)
			settingsFill(gtx, settingsBounds(gtx), btnR, f.p.Background)
			settingsStroke(gtx, settingsBounds(gtx), btnR, 1, f.p.Line)
			drawGlyph(gtx, theme.WithAlpha(f.p.Secondary, 110))
		})
		return
	}
	f.button(gtx, r, b, description, func(gtx layout.Context) {
		bg := f.p.Surface
		border := f.p.Line
		ink := f.p.Secondary
		if b.Hovered() || b.Pressed() {
			bg = f.p.Hover
			border = theme.Blend(f.p.Line, f.p.Accent, 0.50)
			ink = f.p.Text
		}
		settingsFill(gtx, settingsBounds(gtx), btnR, bg)
		settingsStroke(gtx, settingsBounds(gtx), btnR, 1, border)
		drawGlyph(gtx, ink)
	})
}

func (f settingsFrame) pluginRowIconAction(gtx layout.Context, r image.Rectangle, b *widget.Clickable, iconName, description string, danger, disabled bool) {
	btnR := f.radius(7)
	ic := gtx.Dp(15)
	drawGlyph := func(gtx layout.Context, ink color.NRGBA) {
		box := settingsBounds(gtx)
		ir := image.Rect((box.Dx()-ic)/2, (box.Dy()-ic)/2, (box.Dx()+ic)/2, (box.Dy()+ic)/2)
		DrawIcon(gtx, ir, iconName, ink)
	}
	if disabled {
		settingsArea(gtx, r, func(gtx layout.Context) {
			semantic.Button.Add(gtx.Ops)
			semantic.DescriptionOp(description).Add(gtx.Ops)
			semantic.EnabledOp(false).Add(gtx.Ops)
			settingsFill(gtx, settingsBounds(gtx), btnR, theme.WithAlpha(f.p.Background, 140))
			settingsStroke(gtx, settingsBounds(gtx), btnR, 1, theme.WithAlpha(f.p.Line, 120))
			drawGlyph(gtx, theme.WithAlpha(f.p.Secondary, 100))
		})
		return
	}
	f.button(gtx, r, b, description, func(gtx layout.Context) {
		bg := theme.Blend(f.p.Surface, f.p.Background, 0.45)
		border := theme.WithAlpha(f.p.Line, 160)
		ink := f.p.Secondary
		if b.Hovered() || b.Pressed() {
			if danger {
				bg = f.p.WarningBg
				border = theme.WithAlpha(f.p.Warning, 150)
				ink = f.p.Warning
			} else {
				bg = f.p.Hover
				border = theme.Blend(f.p.Line, f.p.Accent, 0.50)
				ink = f.p.Text
			}
		}
		settingsFill(gtx, settingsBounds(gtx), btnR, bg)
		settingsStroke(gtx, settingsBounds(gtx), btnR, 1, border)
		drawGlyph(gtx, ink)
	})
}

func (f settingsFrame) pluginPermissionInfo(perm string) (title, desc string) {
	switch perm {
	case "network.http":
		return f.tr("公开网络访问", "Public internet access"),
			f.tr("仅允许向公网域名发起 HTTP/HTTPS 请求，屏蔽本机与局域网", "HTTP/HTTPS to public internet domains only; blocks local & LAN")
	case "network.local":
		return f.tr("本机与局域网访问", "Local & LAN network access"),
			f.tr("允许访问 127.0.0.1、localhost 与局域网内网服务", "Allows connections to localhost and private LAN addresses")
	case "audio.play":
		return f.tr("音频播放", "Audio playback"),
			f.tr("通过宿主音频引擎播放、定位和控制音量", "Play, seek, and control audio output through the host engine")
	case "files.directory":
		return f.tr("授权目录访问", "Authorized folder access"),
			f.tr("仅读写你手动选择并授权的本地目录", "Access only local folders you explicitly select and authorize")
	case "apps.read":
		return f.tr("应用列表", "Read app list"),
			f.tr("读取本机已安装应用名称与图标用于搜索和分组", "Read installed application names and icons for search and groups")
	case "apps.launch":
		return f.tr("启动应用", "Launch applications"),
			f.tr("由用户操作触发启动已安装的应用程序", "Launch installed applications when triggered by the user")
	case "paths.open":
		return f.tr("打开文件与目录", "Open files & folders"),
			f.tr("调用系统默认程序打开文件或在资源管理器中显示", "Open files with the system default handler or reveal in Explorer")
	case "urls.open":
		return f.tr("打开网页链接", "Open web links"),
			f.tr("调用系统默认浏览器打开外部网页链接", "Open external URLs in the system default browser")
	case "wallpaper.set":
		return f.tr("设置桌面壁纸", "Set desktop wallpaper"),
			f.tr("将所选本地图片设为 Windows 桌面壁纸", "Apply a chosen local image as the Windows desktop wallpaper")
	default:
		if strings.HasPrefix(perm, "service:") {
			svc := strings.TrimPrefix(perm, "service:")
			return f.tr("插件服务调用", "Plugin service call"),
				f.tr("调用其他插件公开的服务能力：", "Invoke public plugin service: ") + svc
		}
		return perm, f.tr("插件声明的宿主扩展能力", "Host capability declared by this plugin")
	}
}

func (f settingsFrame) pluginMissingPermissions(plugin SettingsPlugin) int {
	missing := 0
	for _, perm := range plugin.RequestedPermissions {
		if !slices.Contains(plugin.GrantedPermissions, perm) {
			missing++
		}
	}
	return missing
}

func (f settingsFrame) pluginPermissionsExpanded(plugin SettingsPlugin) bool {
	return len(plugin.RequestedPermissions) > 0 && f.expandedPluginPerms == plugin.ID
}

func (f settingsFrame) pluginDrawerHeight(gtx layout.Context, plugin SettingsPlugin) int {
	if !f.pluginPermissionsExpanded(plugin) {
		return 0
	}
	p := gtx.Dp
	return p(30) + len(plugin.RequestedPermissions)*p(44) + p(12)
}

func (p SettingsPlugin) hasAbnormalStatus() bool {
	return p.State != "" && p.State != "running" && p.State != "disabled" && p.Status != ""
}

func (p SettingsPlugin) hasCompactSubRow(compact bool) bool {
	if !compact {
		return false
	}
	hasLine2 := p.Description != "" && p.SourceRepo != ""
	return hasLine2 || p.Official || len(p.RequestedPermissions) > 0 || p.FullSystemAccess || p.hasAbnormalStatus()
}

func (f settingsFrame) pluginHeaderHeight(gtx layout.Context, plugin SettingsPlugin) int {
	p := gtx.Dp
	if plugin.hasCompactSubRow(f.isPluginsCompact(gtx)) {
		return p(86)
	}
	return p(64)
}

func (f settingsFrame) pluginHeight(gtx layout.Context, plugin SettingsPlugin) int {
	height := f.pluginHeaderHeight(gtx, plugin) + f.pluginDrawerHeight(gtx, plugin)
	if plugin.Detail != "" {
		height += gtx.Dp(56)
	}
	return height
}

func (f settingsFrame) pluginPermPillLabel(plugin SettingsPlugin) string {
	permCount := len(plugin.RequestedPermissions)
	if permCount == 0 {
		return ""
	}
	if f.pluginMissingPermissions(plugin) > 0 {
		return f.tr("待授权", "Pending")
	}
	if plugin.FullSystemAccess {
		return f.tr("完全权限", "Full")
	}
	return fmt.Sprintf(f.tr("%d 项权限", "%d perms"), permCount)
}

func (f settingsFrame) pluginRow(gtx layout.Context, plugin SettingsPlugin, drawTopLine bool) {
	p, w, h := gtx.Dp, gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	compact := f.isPluginsCompact(gtx)
	zh := strings.HasPrefix(f.model.Locale, "zh")
	busy := f.model.PluginInstall.Busy

	buttons := f.pluginButtons[plugin.ID]
	if buttons == nil {
		buttons = &settingsPluginButtons{revoke: make(map[string]*widget.Clickable)}
		f.pluginButtons[plugin.ID] = buttons
	}
	if buttons.revoke == nil {
		buttons.revoke = make(map[string]*widget.Clickable)
	}
	if buttons.toggle.Clicked(gtx) && plugin.CanToggle {
		f.emit(SettingsAction{Kind: TogglePlugin, PluginID: plugin.ID, Enabled: !plugin.Enabled})
	}
	if buttons.update.Clicked(gtx) && plugin.CanUpdate && !busy {
		f.emit(SettingsAction{Kind: UpdatePlugin, PluginID: plugin.ID})
	}
	if buttons.uninstall.Clicked(gtx) && plugin.CanUninstall && !busy {
		f.emit(SettingsAction{Kind: UninstallPlugin, PluginID: plugin.ID})
	}
	if buttons.homepage.Clicked(gtx) && plugin.HomepageURL != "" {
		f.emit(SettingsAction{Kind: OpenPluginHomepage, PluginID: plugin.ID})
	}
	if buttons.copy.Clicked(gtx) {
		f.emit(SettingsAction{Kind: CopyDiagnostics, PluginID: plugin.ID, Value: plugin.ID + "\r\n" + plugin.Status + "\r\n" + plugin.Detail})
	}

	iconLeft := p(16)
	textLeft := p(64)
	if compact {
		iconLeft = p(14)
		textLeft = p(58)
	}
	if drawTopLine {
		settingsFill(gtx, image.Rect(textLeft, 0, w-p(16), p(1)), 0, theme.WithAlpha(f.p.Line, 165))
	}

	// Centered 36x36 icon tile inside the 64dp main band.
	bg, fg := f.iconColors(plugin.Icon)
	settingsFill(gtx, image.Rect(iconLeft, p(14), iconLeft+p(36), p(50)), f.radius(9), bg)
	settingsIcon(gtx, image.Rect(iconLeft+p(8), p(22), iconLeft+p(28), p(42)), plugin.Icon, fg)

	// Right control cluster, vertically centered at midY = 32dp.
	midY := p(32)
	f.toggleSwitch(gtx, image.Rect(w-p(56), midY-p(18), w-p(16), midY+p(18)), &buttons.toggle, plugin.Name+" · "+f.tr("启用", "Enabled"), plugin.Enabled, plugin.CanToggle)
	ctrlRight := w - p(62)

	if plugin.CanUpdate {
		updTitle := f.tr("更新", "Update")
		updW := p(54)
		if !zh {
			updW = p(64)
		}
		updRect := image.Rect(ctrlRight-updW, midY-p(13), ctrlRight, midY+p(13))
		f.textButtonWithDescription(gtx, updRect, &buttons.update, updTitle, plugin.Name+" · "+updTitle, true, busy)
		ctrlRight = updRect.Min.X - p(8)
	}

	expanded := f.pluginPermissionsExpanded(plugin)
	missingPerms := f.pluginMissingPermissions(plugin)
	permCount := len(plugin.RequestedPermissions)
	permLabel := f.pluginPermPillLabel(plugin)

	if !compact {
		if permCount > 0 {
			pillW := p(80)
			if !zh {
				pillW = p(84)
			}
			pillRect := image.Rect(ctrlRight-pillW, midY-p(13), ctrlRight, midY+p(13))
			f.drawPermTrigger(gtx, pillRect, &buttons.permToggle, plugin.Name, permLabel, expanded, missingPerms > 0 || plugin.FullSystemAccess)
			ctrlRight = pillRect.Min.X - p(8)
		} else if plugin.FullSystemAccess {
			warnW := p(66)
			if !zh {
				warnW = p(78)
			}
			warnRect := image.Rect(ctrlRight-warnW, midY-p(13), ctrlRight, midY+p(13))
			f.drawFullAccessBadge(gtx, warnRect, plugin.Name)
			ctrlRight = warnRect.Min.X - p(8)
		}
	}

	if plugin.CanUninstall {
		btnSz := p(28)
		uninstTitle := f.tr("卸载", "Uninstall")
		uninstRect := image.Rect(ctrlRight-btnSz, midY-btnSz/2, ctrlRight, midY+btnSz/2)
		f.pluginRowIconAction(gtx, uninstRect, &buttons.uninstall, "trash", plugin.Name+" · "+uninstTitle, true, busy)
		ctrlRight = uninstRect.Min.X - p(6)
	}
	if plugin.HomepageURL != "" {
		btnSz := p(28)
		homeRect := image.Rect(ctrlRight-btnSz, midY-btnSz/2, ctrlRight, midY+btnSz/2)
		f.pluginRowIconAction(gtx, homeRect, &buttons.homepage, "external", plugin.Name+" · "+f.tr("打开主页", "Open homepage"), false, false)
		ctrlRight = homeRect.Min.X - p(6)
	}

	textRight := max(textLeft+p(72), ctrlRight-p(8))
	hasCompactSub := plugin.hasCompactSubRow(compact)

	line2Text := plugin.Description
	inlineRepo := ""
	if !compact && plugin.Description != "" && plugin.SourceRepo != "" {
		inlineRepo = plugin.SourceRepo
	} else if plugin.Description == "" && plugin.SourceRepo != "" {
		line2Text = plugin.SourceRepo
	}

	titleRect := image.Rect(textLeft, p(11), textRight, p(33))
	if line2Text == "" && !hasCompactSub {
		titleRect = image.Rect(textLeft, p(20), textRight, p(44))
	}
	f.pluginTitle(gtx, titleRect, plugin, !compact, inlineRepo)

	if line2Text != "" {
		f.label(gtx, image.Rect(textLeft, p(34), textRight, p(53)), line2Text, 12.5, font.Normal, f.p.Secondary, layout.W)
	}

	if hasCompactSub {
		f.pluginCompactMetaRow(gtx, plugin, buttons, textLeft, p(56))
	}

	drawerTop := f.pluginHeaderHeight(gtx, plugin)
	if expanded {
		drawerH := f.pluginDrawerHeight(gtx, plugin) - p(12)
		drawerLeft := textLeft
		if compact {
			drawerLeft = p(14)
		}
		drawer := image.Rect(drawerLeft, drawerTop, w-p(16), drawerTop+drawerH)
		drawerR := f.radius(8)
		settingsFill(gtx, drawer, drawerR, f.p.Background)
		settingsStroke(gtx, drawer, drawerR, 1, f.p.Line)

		hdrH := p(30)
		hdrText := f.tr("已声明权限 · 撤销权限后将自动停用此插件", "Declared permissions · Revoking a permission disables this plugin")
		if plugin.FullSystemAccess {
			hdrText = f.tr("原生插件（完全系统权限）· 以下为额外声明的宿主能力", "Native DLL (Full System Access) · Declared host shell capabilities")
		}
		f.label(gtx, image.Rect(drawer.Min.X+p(12), drawer.Min.Y, drawer.Max.X-p(12), drawer.Min.Y+hdrH),
			hdrText, 11, font.Medium, f.p.Secondary, layout.W)

		rowH := p(44)
		for i, perm := range plugin.RequestedPermissions {
			ry := drawer.Min.Y + hdrH + i*rowH
			settingsFill(gtx, image.Rect(drawer.Min.X+p(10), ry, drawer.Max.X-p(10), ry+p(1)), 0, f.p.Line)
			granted := slices.Contains(plugin.GrantedPermissions, perm)
			title, desc := f.pluginPermissionInfo(perm)

			dotInk := f.p.Warning
			if granted {
				dotInk = f.p.Accent
			}
			settingsFill(gtx, image.Rect(drawer.Min.X+p(12), ry+p(13), drawer.Min.X+p(18), ry+p(19)), 3, dotInk)

			actionW := p(68)
			permTextRight := drawer.Max.X - actionW - p(14)
			f.label(gtx, image.Rect(drawer.Min.X+p(26), ry+p(5), permTextRight, ry+p(24)),
				title+"  ·  "+perm, 12, font.SemiBold, f.p.Text, layout.W)
			f.label(gtx, image.Rect(drawer.Min.X+p(26), ry+p(23), permTextRight, ry+p(40)),
				desc, 11, font.Normal, f.p.Secondary, layout.W)

			actRect := image.Rect(drawer.Max.X-actionW-p(10), ry+p(9), drawer.Max.X-p(10), ry+rowH-p(9))
			if granted {
				clk := buttons.revoke[perm]
				if clk == nil {
					clk = new(widget.Clickable)
					buttons.revoke[perm] = clk
				}
				if clk.Clicked(gtx) {
					f.emit(SettingsAction{Kind: RevokePermission, PluginID: plugin.ID, Value: perm})
				}
				f.button(gtx, actRect, clk, plugin.Name+" · "+f.tr("撤销权限 ", "Revoke ")+title, func(gtx layout.Context) {
					box := settingsBounds(gtx)
					rad := f.radius(6)
					if clk.Hovered() {
						settingsFill(gtx, box, rad, f.p.WarningBg)
						settingsStroke(gtx, box, rad, 1, theme.WithAlpha(f.p.Warning, 140))
						f.label(gtx, box, f.tr("撤销", "Revoke"), 11.5, font.SemiBold, f.p.Warning, layout.Center)
					} else {
						settingsFill(gtx, box, rad, f.p.Surface)
						settingsStroke(gtx, box, rad, 1, f.p.Line)
						f.label(gtx, box, f.tr("撤销", "Revoke"), 11.5, font.Medium, f.p.Secondary, layout.Center)
					}
				})
			} else {
				f.label(gtx, actRect, f.tr("未授权", "Not granted"), 11, font.Medium, f.p.Warning, layout.Center)
			}
		}
	}

	if plugin.Detail != "" {
		start := h - p(56)
		detailLeft := textLeft
		if compact {
			detailLeft = p(14)
		}
		detail := image.Rect(detailLeft, start, w-p(16), h-p(10))
		settingsFill(gtx, detail, f.radius(7), f.p.WarningBg)
		copyWidth := p(116)
		f.paragraph(gtx, image.Rect(detail.Min.X+p(10), detail.Min.Y, detail.Max.X-copyWidth, detail.Max.Y), plugin.Detail, f.p.Warning, 2)
		f.button(gtx, image.Rect(detail.Max.X-copyWidth, detail.Min.Y, detail.Max.X-p(4), detail.Max.Y), &buttons.copy, f.tr("复制诊断信息", "Copy diagnostics"), func(gtx layout.Context) {
			f.label(gtx, settingsBounds(gtx), f.tr("复制诊断信息", "Copy diagnostics"), 11.5, font.SemiBold, f.p.Warning, layout.Center)
		})
	}
}

func (f settingsFrame) pluginTitle(gtx layout.Context, r image.Rectangle, plugin SettingsPlugin, showBadges bool, inlineRepo string) {
	p := gtx.Dp
	zh := strings.HasPrefix(f.model.Locale, "zh")
	showOfficial := showBadges && plugin.Official
	showRuntime := showBadges && plugin.Runtime != "" && !strings.EqualFold(plugin.Runtime, "lua")
	showAbnormal := showBadges && plugin.hasAbnormalStatus()

	settingsArea(gtx, r, func(gtx layout.Context) {
		totalW := gtx.Constraints.Max.X
		reservedW := 0
		officialLabel := f.tr("官方", "Official")
		officialW := p(38)
		if !zh {
			officialW = p(52)
		}
		if showOfficial {
			reservedW += officialW + p(7)
		}
		runtimeText := strings.ToUpper(plugin.Runtime)
		runtimeW := max(p(34), p(unit.Dp(len(runtimeText)*7+14)))
		if showRuntime {
			reservedW += runtimeW + p(7)
		}
		statusW := max(p(52), p(unit.Dp(len([]rune(plugin.Status))*11+14)))
		if showAbnormal {
			reservedW += statusW + p(7)
		}

		verText := ""
		verColor := f.p.Secondary
		if plugin.Version != "" {
			verText = "v" + plugin.Version
			if plugin.AvailableVersion != "" {
				verText += " → v" + plugin.AvailableVersion
				if f.model.HighContrast {
					verColor = f.p.Text
				} else {
					verColor = f.p.Accent
				}
			}
		}

		var children []layout.FlexChild
		nameMaxW := max(p(56), totalW-reservedW)
		if verText != "" {
			verReserve := min(totalW/2, p(unit.Dp(len(verText)*7+14)))
			nameMaxW = max(p(48), totalW-reservedW-verReserve)
		}
		if inlineRepo != "" {
			nameMaxW = min(nameMaxW, max(p(80), totalW/2))
		}

		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = 0
			gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, nameMaxW)
			name := material.Label(f.theme, 14, plugin.Name)
			name.Color, name.Font.Typeface, name.Font.Weight, name.MaxLines = f.p.Text, f.typeface(), font.SemiBold, 1
			return name.Layout(gtx)
		}))

		if verText != "" {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = 0
				version := material.Label(f.theme, 12, verText)
				version.Color, version.Font.Typeface, version.MaxLines = verColor, f.typeface(), 1
				if plugin.AvailableVersion != "" {
					version.Font.Weight = font.Medium
				}
				off := op.Offset(image.Pt(0, p(1))).Push(gtx.Ops)
				dims := version.Layout(gtx)
				off.Pop()
				return dims
			}))
		}

		if showOfficial {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				sz := image.Pt(officialW, p(19))
				gtx.Constraints = layout.Exact(sz)
				f.drawOfficialPill(gtx, image.Rectangle{Max: sz}, officialLabel)
				return layout.Dimensions{Size: sz}
			}))
		}

		if showRuntime {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				sz := image.Pt(runtimeW, p(19))
				gtx.Constraints = layout.Exact(sz)
				box := image.Rectangle{Max: sz}
				if plugin.FullSystemAccess {
					settingsFill(gtx, box, f.radius(4), f.p.WarningBg)
					settingsStroke(gtx, box, f.radius(4), 1, theme.WithAlpha(f.p.Warning, 110))
					f.monoLabel(gtx, box, runtimeText, 10, font.Medium, f.p.Warning, layout.Center)
				} else {
					settingsFill(gtx, box, f.radius(4), f.p.Background)
					settingsStroke(gtx, box, f.radius(4), 1, f.p.Line)
					f.monoLabel(gtx, box, runtimeText, 10, font.Medium, f.p.Secondary, layout.Center)
				}
				return layout.Dimensions{Size: sz}
			}))
		}

		if showAbnormal {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				sz := image.Pt(statusW, p(19))
				gtx.Constraints = layout.Exact(sz)
				box := image.Rectangle{Max: sz}
				settingsFill(gtx, box, f.radius(4), f.p.WarningBg)
				settingsStroke(gtx, box, f.radius(4), 1, theme.WithAlpha(f.p.Warning, 110))
				f.label(gtx, box, plugin.Status, 10.5, font.Medium, f.p.Warning, layout.Center)
				return layout.Dimensions{Size: sz}
			}))
		}

		if inlineRepo != "" {
			children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				if gtx.Constraints.Max.X < p(48) {
					return layout.Dimensions{}
				}
				gtx.Constraints.Min.X = 0
				return layout.Flex{Alignment: layout.Middle, Gap: p(6)}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						sz := p(2)
						settingsFill(gtx, image.Rect(0, 0, sz, sz), 1, theme.WithAlpha(f.p.Secondary, 130))
						return layout.Dimensions{Size: image.Pt(sz, sz)}
					}),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = 0
						repo := material.Label(f.theme, 11.5, inlineRepo)
						repo.Color = theme.WithAlpha(f.p.Secondary, 185)
						repo.Font.Typeface = f.typeface()
						repo.MaxLines = 1
						off := op.Offset(image.Pt(0, p(1))).Push(gtx.Ops)
						dims := repo.Layout(gtx)
						off.Pop()
						return dims
					}),
				)
			}))
		}

		layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle, Gap: p(7)}.Layout(gtx, children...)
		})
	})
}

func (f settingsFrame) drawOfficialPill(gtx layout.Context, r image.Rectangle, label string) {
	ink := f.p.Accent
	if f.model.HighContrast {
		ink = f.p.OnAccent
	}
	settingsFill(gtx, r, f.radius(4), f.p.Selected)
	settingsStroke(gtx, r, f.radius(4), 1, theme.WithAlpha(f.p.Accent, 95))
	f.label(gtx, r, label, 10.5, font.Medium, ink, layout.Center)
}

func (f settingsFrame) drawFullAccessBadge(gtx layout.Context, r image.Rectangle, pluginName string) {
	fullLabel := f.tr("完全权限", "Full access")
	settingsArea(gtx, r, func(gtx layout.Context) {
		semantic.DescriptionOp(pluginName + " · " + fullLabel).Add(gtx.Ops)
		box := settingsBounds(gtx)
		settingsFill(gtx, box, f.radius(6), f.p.WarningBg)
		settingsStroke(gtx, box, f.radius(6), 1, theme.WithAlpha(f.p.Warning, 110))
		f.label(gtx, box, fullLabel, 11, font.Medium, f.p.Warning, layout.Center)
	})
}

func (f settingsFrame) pluginCompactMetaRow(gtx layout.Context, plugin SettingsPlugin, buttons *settingsPluginButtons, left, y int) {
	p := gtx.Dp
	zh := strings.HasPrefix(f.model.Locale, "zh")
	rowH := p(22)
	rightLimit := gtx.Constraints.Max.X - p(14)

	if len(plugin.RequestedPermissions) > 0 {
		pillW := p(76)
		if !zh {
			pillW = p(80)
		}
		pillRect := image.Rect(rightLimit-pillW, y, rightLimit, y+rowH)
		expanded := f.pluginPermissionsExpanded(plugin)
		hasWarn := f.pluginMissingPermissions(plugin) > 0 || plugin.FullSystemAccess
		f.drawPermTrigger(gtx, pillRect, &buttons.permToggle, plugin.Name, f.pluginPermPillLabel(plugin), expanded, hasWarn)
		rightLimit = pillRect.Min.X - p(8)
	}

	x := left
	if plugin.Official {
		officialLabel := f.tr("官方", "Official")
		pillW := p(38)
		if !zh {
			pillW = p(52)
		}
		if x+pillW <= rightLimit {
			f.drawOfficialPill(gtx, image.Rect(x, y+p(1), x+pillW, y+rowH-p(1)), officialLabel)
			x += pillW + p(8)
		}
	}
	if plugin.FullSystemAccess && len(plugin.RequestedPermissions) == 0 {
		warnW := p(62)
		if !zh {
			warnW = p(74)
		}
		if x+warnW <= rightLimit {
			f.drawFullAccessBadge(gtx, image.Rect(x, y, x+warnW, y+rowH), plugin.Name)
			x += warnW + p(8)
		}
	}
	if plugin.Description != "" && plugin.SourceRepo != "" && x < rightLimit {
		f.label(gtx, image.Rect(x, y, rightLimit, y+rowH), plugin.SourceRepo, 11.5, font.Medium, theme.WithAlpha(f.p.Secondary, 200), layout.W)
	}
}

func (f settingsFrame) drawPermTrigger(gtx layout.Context, r image.Rectangle, clk *widget.Clickable, pluginName, label string, expanded, hasMissing bool) {
	p := gtx.Dp
	f.button(gtx, r, clk, pluginName+" · "+f.tr("管理权限", "Manage permissions"), func(gtx layout.Context) {
		box := settingsBounds(gtx)
		rad := f.radius(6)
		fill := theme.Blend(f.p.Surface, f.p.Background, 0.55)
		stroke := theme.WithAlpha(f.p.Line, 175)
		ink := f.p.Secondary
		if hasMissing {
			fill = f.p.WarningBg
			stroke = theme.WithAlpha(f.p.Warning, 110)
			ink = f.p.Warning
		} else if expanded {
			fill = f.p.Selected
			stroke = theme.WithAlpha(f.p.Accent, 115)
			ink = f.p.Accent
		} else if clk.Hovered() {
			fill = f.p.Hover
			ink = f.p.Text
		}
		if f.model.HighContrast {
			ink = f.p.Text
			stroke = f.p.Line
		}
		settingsFill(gtx, box, rad, fill)
		settingsStroke(gtx, box, rad, 1, stroke)
		iconName := "chevron-down"
		if expanded {
			iconName = "chevron-up"
		}
		layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle, Gap: p(4)}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					lbl := material.Label(f.theme, 11, label)
					lbl.Color, lbl.Font.Typeface, lbl.Font.Weight, lbl.MaxLines = ink, f.typeface(), font.Medium, 1
					return lbl.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					sz := p(10)
					DrawIcon(gtx, image.Rect(0, 0, sz, sz), iconName, ink)
					return layout.Dimensions{Size: image.Pt(sz, sz)}
				}),
			)
		})
	})
}

func (f settingsFrame) iconColors(icon string) (color.NRGBA, color.NRGBA) {
	if f.model.HighContrast {
		return f.p.Surface, f.p.Text
	}
	if f.isDark() {
		var tint color.NRGBA
		switch icon {
		case "search":
			tint = settingsColor(0x38bdf8)
		case "folder":
			tint = settingsColor(0xf59e0b)
		case "image":
			tint = settingsColor(0xc084fc)
		case "calendar":
			tint = f.p.Accent
		case "music":
			tint = settingsColor(0xf472b6)
		default:
			tint = f.p.Secondary
		}
		return theme.Blend(f.p.Surface, tint, 0.16), tint
	}
	switch icon {
	case "search":
		return settingsColor(0xe5f1ff), settingsColor(0x165e9c)
	case "folder":
		return settingsColor(0xf9ebd3), settingsColor(0x895122)
	case "image":
		return settingsColor(0xede8fc), settingsColor(0x645095)
	case "calendar":
		return settingsColor(0xe1f1ea), settingsColor(0x14665b)
	case "music":
		return settingsColor(0xfce7f3), settingsColor(0x9d174d)
	default:
		return settingsColor(0xe6edef), settingsColor(0x355c6b)
	}
}
