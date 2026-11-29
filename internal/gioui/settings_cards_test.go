package gioui

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"quailcrate/internal/theme"
)

func TestCardsPageListsWidgetsBySource(t *testing.T) {
	view := NewSettingsView()
	var router input.Router
	gtx := layout.Context{
		Ops: new(op.Ops), Source: router.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1040, 680)),
	}
	m := SettingsModel{
		Locale: "en-US", Appearance: theme.DefaultConfig(),
		Widgets: []SettingsWidgetSource{{
			PluginID: "quailcrate.calendar", Name: "Desktop Calendar", Icon: "calendar",
			Widgets: []SettingsWidget{{Type: "month", Title: "Calendar", Width: 330, Height: 312, Instances: 1}},
		}},
	}
	frame := func() {
		gtx.Reset()
		gtx.Now = time.Now()
		view.Layout(gtx, m, func(SettingsAction) {})
		router.Frame(gtx.Ops)
	}
	frame()
	view.nav[cardsPage].Click()
	frame()
	if view.CurrentPage() != PageCards {
		t.Fatalf("page = %q, want %q", view.CurrentPage(), PageCards)
	}
	if view.cardButtons["quailcrate.calendar\nmonth"] == nil {
		t.Fatal("cards page did not render the widget card")
	}
	if view.cardsList.Position.Count != 2 {
		t.Fatalf("rows = %d, want one source header and one card", view.cardsList.Position.Count)
	}
}
