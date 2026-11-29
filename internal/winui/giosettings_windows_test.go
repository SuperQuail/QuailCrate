package winui

import (
	"testing"

	"quailcrate/internal/gioui"
	v2 "quailcrate/pluginapi/v2"
)

func TestWithHostSectionsPutsCardsFirst(t *testing.T) {
	u := &UI{locale: "en-US"}
	def := &v2.Settings{UIVersion: 2, Title: "Workbench", Sections: []v2.SettingsSection{
		{ID: gioui.PageGeneral, Title: "General", Cards: []v2.SettingsCard{{Type: "hotkey", Title: "Hotkey"}}},
	}}
	shell := u.withHostSections(def)
	if len(shell.Sections) == 0 || shell.Sections[0].ID != gioui.PageCards {
		t.Fatalf("sections = %+v, want the cards page first", shell.Sections)
	}
	if shell.Section(gioui.PageGeneral) == nil {
		t.Fatal("host sections dropped the declared general page")
	}
	// A definition that already declares cards must not gain a second section.
	again := u.withHostSections(shell)
	cards := 0
	for _, section := range again.Sections {
		if section.ID == gioui.PageCards {
			cards++
		}
	}
	if cards != 1 {
		t.Fatalf("cards sections = %d, want 1", cards)
	}
}
