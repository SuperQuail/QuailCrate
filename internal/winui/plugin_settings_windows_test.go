package winui

import (
	"slices"
	"testing"

	"quailcrate/internal/gioui"
)

func TestWinUIPluginInstallSnapshotAndActions(t *testing.T) {
	var calls []string
	u := New(Callbacks{
		InstallPlugin:      func() { calls = append(calls, "install") },
		UninstallPlugin:    func(id string) { calls = append(calls, "uninstall "+id) },
		OpenPluginHomepage: func(id string) { calls = append(calls, "homepage "+id) },
		CheckPluginUpdates: func() { calls = append(calls, "check-updates") },
		UpdatePlugin:       func(id string) { calls = append(calls, "update "+id) },
		UpdateAllPlugins:   func() { calls = append(calls, "update-all") },
	})
	u.SetPlugins([]Plugin{
		{ID: "example.counter", CanUninstall: true, CanUpdate: true, AvailableVersion: "1.1.0", HomepageURL: "https://github.com/owner/counter"},
		{ID: "quailcrate.calendar", Bundled: true},
	})
	status := PluginInstall{Busy: true, UpdateCount: 1, Message: "Downloading…"}
	u.SetPluginInstall(status)
	drainUIQueue(t, u, nil)
	if got := u.settingsModel().PluginInstall; got != status {
		t.Fatalf("plugin installation snapshot = %+v, want %+v", got, status)
	}
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.InstallPluginFromGitHub})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UninstallPlugin, PluginID: "example.counter"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.CheckPluginUpdates})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UpdatePlugin, PluginID: "example.counter"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UpdateAllPlugins})
	if len(calls) != 0 {
		t.Fatalf("dispatched actions while busy: %v", calls)
	}

	u.SetPluginInstall(PluginInstall{CheckingUpdates: true, UpdateCount: 1})
	drainUIQueue(t, u, nil)
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.CheckPluginUpdates})
	if len(calls) != 0 {
		t.Fatalf("dispatched CheckPluginUpdates while CheckingUpdates: %v", calls)
	}

	u.SetPluginInstall(PluginInstall{UpdateCount: 1})
	drainUIQueue(t, u, nil)
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.InstallPluginFromGitHub})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UninstallPlugin, PluginID: "quailcrate.calendar"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UninstallPlugin, PluginID: "example.counter"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.OpenPluginHomepage, PluginID: "quailcrate.calendar"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.OpenPluginHomepage, PluginID: "example.counter"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.CheckPluginUpdates})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UpdatePlugin, PluginID: "quailcrate.calendar"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UpdatePlugin, PluginID: "example.counter"})
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UpdateAllPlugins})
	if want := []string{
		"install", "uninstall example.counter", "homepage example.counter",
		"check-updates", "update example.counter", "update-all",
	}; !slices.Equal(calls, want) {
		t.Fatalf("dispatched actions = %v, want %v", calls, want)
	}

	calls = nil
	u.SetPluginInstall(PluginInstall{UpdateCount: 0})
	drainUIQueue(t, u, nil)
	u.handleGioSettingsAction(gioui.SettingsAction{Kind: gioui.UpdateAllPlugins})
	if len(calls) != 0 {
		t.Fatalf("dispatched UpdateAllPlugins when UpdateCount == 0: %v", calls)
	}
}
