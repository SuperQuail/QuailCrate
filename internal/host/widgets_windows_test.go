package host

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quailcrate/internal/plugins"
	"quailcrate/internal/store"
	"quailcrate/internal/winui"
	v1 "quailcrate/pluginapi/v1"
)

func TestAddWidgetCreatesInstanceFromCard(t *testing.T) {
	const id = "test.cards"
	const script = `
return function(request)
    local data = {}
    if request.op == "init" then
        data.widgets = { { id = "note", title = "Note", width = 300, height = 200 } }
    elseif request.op == "widget_state" then
        data.view = { title = "Note " .. tostring(request.payload.widgetId), uiVersion = 2,
            root = { type = "column", id = "body" } }
    elseif request.op == "event" and (request.payload.event or {}).type == "widget.create" then
        -- Same contract a command uses: return state for the new instance.
        data.state = { created = request.payload.event.widgetId }
        data.actions = { { type = "widget.refresh", widgetId = request.payload.event.widgetId } }
    end
    return { requestId = request.requestId, ok = true, data = data }
end`
	dir := t.TempDir()
	entry := filepath.Join(dir, "plugin.lua")
	if err := os.WriteFile(entry, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h := New(db, slog.New(slog.DiscardHandler), "", "", nil)
	t.Cleanup(h.cancel)
	h.ui = winui.New(winui.Callbacks{})
	rec := &record{
		info: winui.Plugin{ID: id, Name: "Cards"},
		pkg: plugins.Package{Dir: dir, Entry: entry, Manifest: v1.Manifest{
			ID: id, Name: "Cards", Version: "1.0.0", SchemaVersion: 2,
			HostAPIVersion: 2, UIVersion: 2, Runtime: "lua", Entry: "plugin.lua", Contributes: []string{"widgets"},
		}},
	}
	h.records[id] = rec
	h.enable(rec, nil)
	t.Cleanup(func() { h.disable(rec) })

	if rec.info.State != "running" {
		t.Fatalf("enable failed: state=%q detail=%q", rec.info.State, rec.info.Detail)
	}
	sources := h.widgetSources()
	if len(sources) != 1 || len(sources[0].Widgets) != 1 || sources[0].Widgets[0].Type != "note" {
		t.Fatalf("sources = %+v", sources)
	}
	// A card with no instance still previews: the plugin is asked for the view
	// its instance would show, which is what the gallery and drag ghost draw.
	if card := sources[0].Widgets[0]; card.Instances != 0 || card.View == nil {
		t.Fatalf("card preview = %+v, want a preview view before any instance exists", card)
	}
	h.addWidget(id, "note", "MONITOR", 120, 80)
	snapshot, err := db.Snapshot(h.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Widgets) != 1 {
		t.Fatalf("widgets = %+v, want one instance", snapshot.Widgets)
	}
	if got := snapshot.Widgets[0]; !got.Placed || got.X != 120 || got.Y != 80 || got.Monitor != "MONITOR" {
		t.Fatalf("dropped widget = %+v, want placed at the drop point", got)
	}
	// The plugin initialises the instance and the host persists that state, so
	// the widget is a first-class instance rather than a bare row.
	if !strings.Contains(string(snapshot.State), `"created":"note"`) {
		t.Fatalf("state after creation = %s, want the plugin's initial state", snapshot.State)
	}
	h.addWidget(id, "note", "MONITOR", 10, 10)
	if snapshot, err = db.Snapshot(h.ctx, id); err != nil || len(snapshot.Widgets) != 2 {
		t.Fatalf("second card drop = %+v, err = %v", snapshot.Widgets, err)
	}
	// The settings page previews a live instance, so the card carries its view.
	if card := h.widgetSources()[0].Widgets[0]; card.Instances != 2 || card.View == nil {
		t.Fatalf("card preview = %+v, want two instances and a live view", card)
	}
	// Removing a dropped card deletes only that instance; the card stays in the
	// gallery and can be dragged out again.
	h.removeWidget(id, snapshot.Widgets[0].ID)
	if snapshot, err = db.Snapshot(h.ctx, id); err != nil || len(snapshot.Widgets) != 1 {
		t.Fatalf("after removal = %+v, err = %v", snapshot.Widgets, err)
	}
	if card := h.widgetSources()[0].Widgets[0]; card.Instances != 1 || card.View == nil {
		t.Fatalf("card after removal = %+v, want one instance and a preview", card)
	}
}

func TestWidgetSourcesGroupCardsByPlugin(t *testing.T) {
	rec := &record{
		generation: 2,
		info:       winui.Plugin{Name: "Desktop Calendar", Icon: "calendar"},
		registration: v1.Data{Widgets: []v1.WidgetDefinition{
			{ID: "month", Title: "Calendar", Width: 330, Height: 312},
			{ID: "agenda", Title: "Agenda", Width: 300, Height: 200},
		}},
		widgets: []winui.Widget{{ID: "month", Type: "month"}, {ID: "month-2", Type: "month"}},
	}
	h := Host{records: map[string]*record{"quailcrate.calendar": rec}}
	sources := h.widgetSources()
	if len(sources) != 1 || sources[0].Name != "Desktop Calendar" || len(sources[0].Widgets) != 2 {
		t.Fatalf("sources = %+v", sources)
	}
	if got := sources[0].Widgets[0]; got.Type != "month" || got.Instances != 2 {
		t.Fatalf("month card = %+v, want two instances", got)
	}
	if got := sources[0].Widgets[1]; got.Type != "agenda" || got.Instances != 0 {
		t.Fatalf("agenda card = %+v, want no instances", got)
	}
}

func TestNextWidgetInstanceID(t *testing.T) {
	existing := []store.Widget{{ID: "month"}, {ID: "month-2"}}
	if got := nextWidgetInstanceID("month", existing); got != "month-3" {
		t.Fatalf("id = %q, want month-3", got)
	}
	if got := nextWidgetInstanceID("agenda", existing); got != "agenda" {
		t.Fatalf("id = %q, want agenda", got)
	}
}

func TestWidgetLayoutSaveOrder(t *testing.T) {
	const plugin = "example.widgets"
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Apply(ctx, plugin, store.Mutations{Create: []store.Widget{
		{ID: "clock", Type: "clock"}, {ID: "hidden", Type: "clock"},
	}}); err != nil {
		t.Fatal(err)
	}
	rec := &record{
		generation: 2, lifetime: ctx,
		widgets: []winui.Widget{{ID: "clock", Generation: 2}},
	}
	h := Host{ctx: ctx, db: db, records: map[string]*record{plugin: rec}}
	latest := winui.Layout{Revision: 2, AlwaysOnTop: true}
	h.move(plugin, "clock", 2, latest)
	h.move(plugin, "clock", 2, winui.Layout{Revision: 1})
	h.move(plugin, "clock", 2, winui.Layout{Revision: 2})
	h.move(plugin, "clock", 1, winui.Layout{Revision: 3})
	h.move(plugin, "hidden", 2, latest)
	if got := rec.widgets[0].Layout; got != latest {
		t.Fatalf("host layout = %+v, want %+v", got, latest)
	}
	snap, err := db.Snapshot(ctx, plugin)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Widgets) != 2 || !snap.Widgets[0].AlwaysOnTop || snap.Widgets[1].AlwaysOnTop {
		t.Fatalf("stored widgets = %+v", snap.Widgets)
	}
}
