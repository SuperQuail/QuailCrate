package host

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"quailcrate/internal/plugininstall"
	"quailcrate/internal/plugins"
	"quailcrate/internal/store"
	v1 "quailcrate/pluginapi/v1"
)

type hostZipEntry struct {
	name, content string
}

func buildHostTestZip(t *testing.T, entries ...hostZipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		w, err := zw.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entry.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func hostTLSClient(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	t.Cleanup(tr.CloseIdleConnections)
	tr.Proxy = nil
	tr.TLSClientConfig.ServerName = srv.Listener.Addr().(*net.TCPAddr).IP.String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	return &http.Client{Transport: tr}
}

func nativeEntryBytes(t *testing.T, fallback string) (data []byte, runnable bool) {
	t.Helper()
	if probe := os.Getenv("QUAILCRATE_NATIVE_PROBE"); probe != "" && os.Getenv("QUAILCRATE_NATIVE_RUNNER") != "" {
		raw, err := os.ReadFile(probe)
		if err != nil {
			t.Fatal(err)
		}
		return raw, true
	}
	return []byte(fallback), false
}

func TestSeededOfficialPluginsLifecycle(t *testing.T) {
	h := newInstallHost(t)
	h.confirmDialog = func(title, body string, done func(bool)) {
		t.Fatalf("unexpected confirmation during official seed lifecycle: %s %s", title, body)
	}

	seedsDir := t.TempDir()
	const luaID = "superquail.seed-lua"
	const dllID = "superquail.seed-native"

	luaManifestV1 := `{"id":"superquail.seed-lua","name":"Seed Lua","version":"1.0.0","schemaVersion":2,"hostApiVersion":2,"runtime":"lua","entry":"plugin.lua","permissions":["apps.read"]}`
	luaScriptV1 := `return function(req) return {requestId=req.requestId, ok=true} end`
	luaZipV1 := buildHostTestZip(t, hostZipEntry{"manifest.json", luaManifestV1}, hostZipEntry{"plugin.lua", luaScriptV1})
	luaHashV1 := fmt.Sprintf("%x", sha256.Sum256(luaZipV1))

	dllBytes, runnable := nativeEntryBytes(t, "official-seed-dll-v1")
	dllManifestV1 := `{"id":"superquail.seed-native","name":"Seed Native","version":"1.0.0","schemaVersion":2,"hostApiVersion":2,"runtime":"dll","entry":"seed.dll","platform":"windows/amd64","abiVersion":2,"contributes":["commands","widgets","appTabs"]}`
	dllZipV1 := buildHostTestZip(t, hostZipEntry{"manifest.json", dllManifestV1}, hostZipEntry{"seed.dll", string(dllBytes)})
	dllHashV1 := fmt.Sprintf("%x", sha256.Sum256(dllZipV1))

	for name, body := range map[string][]byte{
		luaID + ".zip": luaZipV1,
		dllID + ".zip": dllZipV1,
	} {
		if err := os.WriteFile(filepath.Join(seedsDir, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	indexBody := fmt.Sprintf(`{
		"schemaVersion": 1,
		"seeds": [
			{"id":%q,"repo":"SuperQuail/seed-lua","tag":"v1.0.0","asset":"seed-lua.zip","sha256":%q,"defaultEnabled":true},
			{"id":%q,"repo":"SuperQuail/seed-native","tag":"v1.0.0","asset":"seed-native.zip","sha256":%q,"defaultEnabled":true}
		]
	}`, luaID, luaHashV1, dllID, dllHashV1)
	if err := os.WriteFile(filepath.Join(seedsDir, "index.json"), []byte(indexBody), 0600); err != nil {
		t.Fatal(err)
	}

	h.ConfigureSeeds(seedsDir)
	h.reconcileSeeds()
	h.scan()

	luaInfo := installInfo(h, luaID)
	if luaInfo.State != "running" || !luaInfo.Official || luaInfo.FullSystemAccess || luaInfo.Version != "1.0.0" {
		t.Fatalf("seeded lua info = %+v", luaInfo)
	}
	dllInfo := installInfo(h, dllID)
	if !dllInfo.Official || dllInfo.FullSystemAccess || dllInfo.Version != "1.0.0" {
		t.Fatalf("seeded official dll info = %+v", dllInfo)
	}
	if runnable && dllInfo.State != "running" {
		t.Fatalf("seeded official dll did not auto-start: %+v", dllInfo)
	}
	if trust, err := h.db.NativeTrust(t.Context(), dllID); err != nil || !trust.Exists {
		t.Fatalf("seeded official dll trust missing: %+v, %v", trust, err)
	}

	// Preserve plugin state and avoid downgrading when user already updated to 1.2.0.
	if err := h.db.Apply(t.Context(), luaID, store.Mutations{State: json.RawMessage(`{"kept":true}`)}); err != nil {
		t.Fatal(err)
	}
	mLua12 := serviceManifest(luaID, "", "")
	mLua12.Version = "1.2.0"
	mLua12.Permissions = []string{"apps.read"}
	pkg12 := installFixture(t, filepath.Join(t.TempDir(), "v12"), mLua12, []byte(luaScriptV1))
	if err := h.commitPluginInstall(plugininstall.StagedPlugin{
		Package:   pkg12,
		Source:    plugininstall.SourceSpec{URL: "https://github.com/SuperQuail/seed-lua", Owner: "superquail", Repo: "seed-lua"},
		RefOrTag:  "v1.2.0",
		AssetName: "seed-lua.zip",
		Official:  true,
	}); err != nil {
		t.Fatal(err)
	}
	h.reconcileSeeds()
	h.scan()
	if info := installInfo(h, luaID); info.Version != "1.2.0" || info.State != "running" {
		t.Fatalf("seed overwrote newer installed version: %+v", info)
	}

	// Host upgrade brings v2.0.0 seed: upgrades smoothly and keeps saved state.
	luaManifestV2 := `{"id":"superquail.seed-lua","name":"Seed Lua","version":"2.0.0","schemaVersion":2,"hostApiVersion":2,"runtime":"lua","entry":"plugin.lua","permissions":["apps.read"]}`
	luaZipV2 := buildHostTestZip(t, hostZipEntry{"manifest.json", luaManifestV2}, hostZipEntry{"plugin.lua", luaScriptV1})
	luaHashV2 := fmt.Sprintf("%x", sha256.Sum256(luaZipV2))
	if err := os.WriteFile(filepath.Join(seedsDir, luaID+".zip"), luaZipV2, 0600); err != nil {
		t.Fatal(err)
	}
	indexV2 := fmt.Sprintf(`{"schemaVersion":1,"seeds":[{"id":%q,"repo":"SuperQuail/seed-lua","tag":"v2.0.0","asset":"seed-lua.zip","sha256":%q,"defaultEnabled":true}]}`, luaID, luaHashV2)
	if err := os.WriteFile(filepath.Join(seedsDir, "index.json"), []byte(indexV2), 0600); err != nil {
		t.Fatal(err)
	}
	h.reconcileSeeds()
	h.scan()
	if info := installInfo(h, luaID); info.Version != "2.0.0" || info.State != "running" {
		t.Fatalf("newer seed did not upgrade: %+v", info)
	}
	if snap, err := h.db.Snapshot(t.Context(), luaID); err != nil || string(snap.State) != `{"kept":true}` {
		t.Fatalf("seed upgrade lost plugin state: %+v, %v", snap, err)
	}

	// Uninstalling a seeded plugin prevents re-seeding on subsequent startups.
	h.confirmDialog = func(_, _ string, done func(bool)) { done(true) }
	h.UninstallPlugin(luaID)
	h.confirmDialog = func(title, body string, done func(bool)) {
		t.Fatalf("uninstalled seed should not reinstall: %s %s", title, body)
	}
	h.reconcileSeeds()
	h.scan()
	h.mu.Lock()
	_, present := h.records[luaID]
	h.mu.Unlock()
	if present {
		t.Fatalf("uninstalled seeded plugin %q was resurrected on reconcileSeeds", luaID)
	}

	// Pre-existing manual install of same version is preserved untouched (keeps disabled state)
	// and if uninstalled later, reconcileSeeds will not resurrect it.
	const preID = "superquail.preinstalled"
	preManifest := `{"id":"superquail.preinstalled","name":"Preinstalled","version":"1.0.0","schemaVersion":2,"hostApiVersion":2,"runtime":"lua","entry":"plugin.lua"}`
	preZip := buildHostTestZip(t, hostZipEntry{"manifest.json", preManifest}, hostZipEntry{"plugin.lua", luaScriptV1})
	preHash := fmt.Sprintf("%x", sha256.Sum256(preZip))
	if err := os.WriteFile(filepath.Join(seedsDir, preID+".zip"), preZip, 0600); err != nil {
		t.Fatal(err)
	}
	prePkg := installFixture(t, filepath.Join(t.TempDir(), "pre"), serviceManifest(preID, "", ""), []byte(luaScriptV1))
	if err := h.commitPluginInstall(plugininstall.StagedPlugin{
		Package: prePkg, Source: plugininstall.SourceSpec{URL: "https://github.com/SuperQuail/pre", Owner: "superquail", Repo: "pre"},
		RefOrTag: "v1.0.0", AssetName: "pre.zip", Official: true,
	}); err != nil {
		t.Fatal(err)
	}
	indexPre := fmt.Sprintf(`{"schemaVersion":1,"seeds":[{"id":%q,"repo":"SuperQuail/pre","tag":"v1.0.0","asset":"pre.zip","sha256":%q,"defaultEnabled":true}]}`, preID, preHash)
	if err := os.WriteFile(filepath.Join(seedsDir, "index.json"), []byte(indexPre), 0600); err != nil {
		t.Fatal(err)
	}
	h.reconcileSeeds()
	h.scan()
	if info := installInfo(h, preID); info.Version != "1.0.0" || info.State != "disabled" || !info.Official {
		t.Fatalf("preinstalled plugin should remain untouched and keep disabled state: %+v", info)
	}
	h.confirmDialog = func(_, _ string, done func(bool)) { done(true) }
	h.UninstallPlugin(preID)
	h.reconcileSeeds()
	h.scan()
	h.mu.Lock()
	_, resurrected := h.records[preID]
	h.mu.Unlock()
	if resurrected {
		t.Fatalf("uninstalled pre-existing plugin %q was resurrected by seed", preID)
	}
}

func TestOfficialNativeInstallNoPromptAndTamperCheck(t *testing.T) {
	h := newInstallHost(t)
	const id = "superquail.official-dll"
	m := v1.Manifest{
		ID: id, Name: "Official Native", Version: "1.0.0", Runtime: "dll", Entry: "official.dll",
		Platform: "windows/amd64", SchemaVersion: 2, HostAPIVersion: 2, ABIVersion: 2,
		Contributes: []string{"commands", "widgets", "appTabs"},
	}
	entry, runnable := nativeEntryBytes(t, "official-binary-v1")
	pkg := installFixture(t, filepath.Join(t.TempDir(), "stage"), m, entry)
	if err := h.commitPluginInstall(plugininstall.StagedPlugin{
		Package: pkg, Source: plugininstall.SourceSpec{URL: "https://github.com/SuperQuail/demo", Owner: "superquail", Repo: "demo"},
		RefOrTag: "v1.0.0", AssetName: "demo-windows-amd64.zip", Official: true,
	}); err != nil {
		t.Fatal(err)
	}
	info := installInfo(h, id)
	if !info.Official || info.FullSystemAccess || info.State != "disabled" {
		t.Fatalf("official native info = %+v", info)
	}

	// First enable runs without third-party risk prompt because official NativeDigest was auto-trusted.
	h.confirmDialog = func(title, body string, done func(bool)) {
		t.Fatalf("unexpected risk prompt for official DLL: %s %s", title, body)
	}
	h.toggle(id, true)
	if pref, err := h.db.Preference(t.Context(), id); err != nil || !pref.Enabled {
		t.Fatalf("official native enable failed: %+v, %v", pref, err)
	}
	if runnable {
		if info := installInfo(h, id); info.State != "running" {
			t.Fatalf("official native did not start cleanly: %+v", info)
		}
	}

	// Modifying native binaries on disk (adding a tampered companion DLL while running)
	// invalidates NativeDigest, stops the worker on rescan, and alerts the user.
	if err := os.WriteFile(filepath.Join(h.userDir, id, "tampered.dll"), []byte("tampered-dll"), 0600); err != nil {
		t.Fatal(err)
	}
	h.scan()
	if info := installInfo(h, id); info.State != "authorization" {
		t.Fatalf("tampered official DLL state = %q, want authorization", info.State)
	}
	var warned string
	h.confirmDialog = func(_, body string, done func(bool)) {
		warned = body
		done(false)
	}
	h.toggle(id, true)
	if !strings.Contains(warned, "binary files have changed") {
		t.Fatalf("expected binary tamper warning, got %q", warned)
	}
}

func TestPluginUpdateCheckAndZeroPromptBatchUpdate(t *testing.T) {
	h := newInstallHost(t)
	const (
		officialID = "superquail.music"
		luaID      = "example.helper"
	)
	officialEntryV1, runnable := nativeEntryBytes(t, "music-v1")
	officialManifestV1 := `{"id":"superquail.music","name":"Music","version":"0.1.0-alpha.1","schemaVersion":2,"hostApiVersion":2,"runtime":"dll","entry":"music.dll","platform":"windows/amd64","abiVersion":2,"contributes":["commands","widgets","appTabs"]}`
	officialZipV2 := buildHostTestZip(t,
		hostZipEntry{"manifest.json", strings.Replace(officialManifestV1, "0.1.0-alpha.1", "0.1.0-alpha.2", 1)},
		hostZipEntry{"music.dll", string(officialEntryV1) + "-v2"},
	)
	if runnable {
		officialZipV2 = buildHostTestZip(t,
			hostZipEntry{"manifest.json", strings.Replace(officialManifestV1, "0.1.0-alpha.1", "0.1.0-alpha.2", 1)},
			hostZipEntry{"music.dll", string(officialEntryV1)},
			hostZipEntry{"companion.dll", "v2"},
		)
	}
	officialSum := fmt.Sprintf("%x", sha256.Sum256(officialZipV2))

	luaScriptV1 := `return function(req)
		local d = {}
		if req.op == "init" then d.commands = {{id = "run", title = "Run"}} end
		if req.op == "command" then d.state = { kept = req.payload.state.kept, ver = "1.0.0" } end
		return {requestId=req.requestId, ok=true, data=d}
	end`
	luaScriptV2 := strings.Replace(luaScriptV1, "1.0.0", "1.1.0", 1)
	luaManifestV2 := `{"id":"example.helper","name":"Helper","version":"1.1.0","schemaVersion":2,"hostApiVersion":2,"runtime":"lua","entry":"plugin.lua","contributes":["commands"]}`
	luaZipV2 := buildHostTestZip(t, hostZipEntry{"manifest.json", luaManifestV2}, hostZipEntry{"plugin.lua", luaScriptV2})

	// Install v1 packages.
	pkgOff1 := installFixture(t, filepath.Join(t.TempDir(), "off1"), v1.Manifest{
		ID: officialID, Name: "Music", Version: "0.1.0-alpha.1", Runtime: "dll", Entry: "music.dll",
		Platform: "windows/amd64", SchemaVersion: 2, HostAPIVersion: 2, ABIVersion: 2,
		Contributes: []string{"commands", "widgets", "appTabs"},
	}, officialEntryV1)
	if err := h.commitPluginInstall(plugininstall.StagedPlugin{
		Package: pkgOff1, Source: plugininstall.SourceSpec{URL: "https://github.com/SuperQuail/quailcrate-music", Owner: "superquail", Repo: "quailcrate-music"},
		RefOrTag: "v0.1.0-alpha.1", AssetName: "music-windows-amd64.zip", Official: true,
	}); err != nil {
		t.Fatal(err)
	}
	mLua1 := serviceManifest(luaID, "", "")
	mLua1.Contributes = []string{"commands"}
	pkgLua1 := installFixture(t, filepath.Join(t.TempDir(), "lua1"), mLua1, []byte(luaScriptV1))
	if err := h.commitPluginInstall(plugininstall.StagedPlugin{
		Package: pkgLua1, Source: plugininstall.SourceSpec{URL: "https://github.com/owner/helper", Owner: "owner", Repo: "helper"},
		RefOrTag: "v1.0.0", AssetName: "helper.qcplugin.zip",
	}); err != nil {
		t.Fatal(err)
	}

	h.confirmDialog = func(_, _ string, done func(bool)) { done(true) }
	h.toggle(officialID, true)
	h.toggle(luaID, true)
	if err := h.db.Apply(t.Context(), luaID, store.Mutations{State: json.RawMessage(`{"kept":77}`)}); err != nil {
		t.Fatal(err)
	}

	var musicChecks int
	h.pluginHTTPClient = hostTLSClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.Host + req.URL.Path {
		case "api.github.com/repos/superquail/quailcrate-music/releases":
			musicChecks++
			if req.Header.Get("If-None-Match") == `"m1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"m1"`)
			fmt.Fprint(w, `[{"tag_name":"v0.1.0-alpha.2","prerelease":true,"assets":[{"name":"music-windows-amd64.zip"},{"name":"music-windows-amd64.zip.sha256"}]}]`)
		case "api.github.com/repos/owner/helper/releases":
			w.Header().Set("ETag", `"h1"`)
			fmt.Fprint(w, `[{"tag_name":"v1.1.0","prerelease":false,"assets":[{"name":"helper.qcplugin.zip"}]}]`)
		case "github.com/superquail/quailcrate-music/releases/download/v0.1.0-alpha.2/music-windows-amd64.zip.sha256":
			fmt.Fprintf(w, "%s  music-windows-amd64.zip\n", officialSum)
		case "github.com/superquail/quailcrate-music/releases/download/v0.1.0-alpha.2/music-windows-amd64.zip":
			w.Write(officialZipV2)
		case "github.com/owner/helper/releases/download/v1.1.0/helper.qcplugin.zip":
			w.Write(luaZipV2)
		default:
			t.Errorf("unexpected HTTP request: %s %s", req.Host, req.URL)
			http.NotFound(w, req)
		}
	})

	h.checkPluginUpdates(true)
	if musicChecks != 1 {
		t.Fatalf("musicChecks = %d, want 1", musicChecks)
	}
	if info := installInfo(h, officialID); !info.CanUpdate || info.AvailableVersion != "0.1.0-alpha.2" {
		t.Fatalf("official update info = %+v", info)
	}
	if info := installInfo(h, luaID); !info.CanUpdate || info.AvailableVersion != "1.1.0" {
		t.Fatalf("lua update info = %+v", info)
	}

	// Second check hits ETag 304 Not Modified without losing update availability.
	h.checkPluginUpdates(true)
	if info := installInfo(h, officialID); !info.CanUpdate || info.AvailableVersion != "0.1.0-alpha.2" {
		t.Fatalf("304 check cleared update availability: %+v", info)
	}

	// Zero-prompt batch update for official DLL + permission-unchanged Lua.
	h.confirmDialog = func(title, body string, done func(bool)) {
		t.Fatalf("unexpected confirmation on official+lua batch update: %s %s", title, body)
	}
	h.UpdateAllPlugins()
	if h.pluginInstall.failed {
		t.Fatalf("batch update failed: %+v", h.pluginInstall)
	}
	if info := installInfo(h, officialID); info.Version != "0.1.0-alpha.2" || info.CanUpdate || info.AvailableVersion != "" || (runnable && info.State != "running") {
		t.Fatalf("updated official info = %+v", info)
	}
	if info := installInfo(h, luaID); info.Version != "1.1.0" || info.CanUpdate || info.State != "running" {
		t.Fatalf("updated lua info = %+v", info)
	}
	if err := h.invoke(luaID, 0, "command", v1.Payload{CommandID: "run"}); err != nil {
		t.Fatal(err)
	}
	snap, err := h.db.Snapshot(t.Context(), luaID)
	if err != nil || !strings.Contains(string(snap.State), `"kept":77`) || !strings.Contains(string(snap.State), `"ver":"1.1.0"`) {
		t.Fatalf("updated lua state = %s, err = %v", snap.State, err)
	}
}

func TestBatchUpdateConsolidatesConfirmations(t *testing.T) {
	h := newInstallHost(t)
	const (
		offID   = "superquail.off"
		thirdID = "example.third-dll"
		luaID   = "example.lua-grants"
	)

	// Official DLL, Third-party DLL, and Lua plugin.
	offEntry, runnable := nativeEntryBytes(t, "off-v1")
	thirdEntry, _ := nativeEntryBytes(t, "third-v1")
	luaScript := `return function(req) return {requestId=req.requestId, ok=true} end`

	installInitial := func(id string, pkg plugins.Package, owner, repo string, official bool) {
		if err := h.commitPluginInstall(plugininstall.StagedPlugin{
			Package: pkg, Source: plugininstall.SourceSpec{URL: "https://github.com/" + owner + "/" + repo, Owner: strings.ToLower(owner), Repo: repo},
			RefOrTag: "v1.0.0", AssetName: "pkg.zip", Official: official,
		}); err != nil {
			t.Fatal(err)
		}
	}

	installInitial(offID, installFixture(t, filepath.Join(t.TempDir(), "off1"), v1.Manifest{
		ID: offID, Name: "Official", Version: "1.0.0", Runtime: "dll", Entry: "off.dll",
		Platform: "windows/amd64", SchemaVersion: 2, HostAPIVersion: 2, ABIVersion: 2,
		Contributes: []string{"commands", "widgets", "appTabs"},
	}, offEntry), "SuperQuail", "off", true)

	installInitial(thirdID, installFixture(t, filepath.Join(t.TempDir(), "third1"), v1.Manifest{
		ID: thirdID, Name: "ThirdDLL", Version: "1.0.0", Runtime: "dll", Entry: "third.dll",
		Platform: "windows/amd64", SchemaVersion: 2, HostAPIVersion: 2, ABIVersion: 2,
		Contributes: []string{"commands", "widgets", "appTabs"},
	}, thirdEntry), "example", "third", false)

	installInitial(luaID, installFixture(t, filepath.Join(t.TempDir(), "lua1"), serviceManifest(luaID, "", ""), []byte(luaScript)),
		"example", "lua", false)

	h.confirmDialog = func(_, _ string, done func(bool)) { done(true) }
	h.toggle(offID, true)
	h.toggle(thirdID, true)
	h.toggle(luaID, true)

	offZipV2 := buildHostTestZip(t,
		hostZipEntry{"manifest.json", `{"id":"superquail.off","name":"Official","version":"1.1.0","schemaVersion":2,"hostApiVersion":2,"runtime":"dll","entry":"off.dll","platform":"windows/amd64","abiVersion":2,"contributes":["commands","widgets","appTabs"]}`},
		hostZipEntry{"off.dll", string(offEntry) + "-v2"},
	)
	thirdZipV2 := buildHostTestZip(t,
		hostZipEntry{"manifest.json", `{"id":"example.third-dll","name":"ThirdDLL","version":"1.1.0","schemaVersion":2,"hostApiVersion":2,"runtime":"dll","entry":"third.dll","platform":"windows/amd64","abiVersion":2,"contributes":["commands","widgets","appTabs"]}`},
		hostZipEntry{"third.dll", string(thirdEntry) + "-v2"},
	)
	if runnable {
		offZipV2 = buildHostTestZip(t,
			hostZipEntry{"manifest.json", `{"id":"superquail.off","name":"Official","version":"1.1.0","schemaVersion":2,"hostApiVersion":2,"runtime":"dll","entry":"off.dll","platform":"windows/amd64","abiVersion":2,"contributes":["commands","widgets","appTabs"]}`},
			hostZipEntry{"off.dll", string(offEntry)},
			hostZipEntry{"companion.dll", "v2"},
		)
		thirdZipV2 = buildHostTestZip(t,
			hostZipEntry{"manifest.json", `{"id":"example.third-dll","name":"ThirdDLL","version":"1.1.0","schemaVersion":2,"hostApiVersion":2,"runtime":"dll","entry":"third.dll","platform":"windows/amd64","abiVersion":2,"contributes":["commands","widgets","appTabs"]}`},
			hostZipEntry{"third.dll", string(thirdEntry)},
			hostZipEntry{"companion.dll", "v2"},
		)
	}
	luaZipV2 := buildHostTestZip(t,
		hostZipEntry{"manifest.json", `{"id":"example.lua-grants","name":"LuaGrants","version":"1.1.0","schemaVersion":2,"hostApiVersion":2,"runtime":"lua","entry":"plugin.lua","permissions":["network.http"]}`},
		hostZipEntry{"plugin.lua", luaScript},
	)

	h.pluginHTTPClient = hostTLSClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.Host + req.URL.Path {
		case "api.github.com/repos/superquail/off/releases":
			fmt.Fprint(w, `[{"tag_name":"v1.1.0","assets":[{"name":"pkg.zip"}]}]`)
		case "api.github.com/repos/example/third/releases":
			fmt.Fprint(w, `[{"tag_name":"v1.1.0","assets":[{"name":"pkg.zip"}]}]`)
		case "api.github.com/repos/example/lua/releases":
			fmt.Fprint(w, `[{"tag_name":"v1.1.0","assets":[{"name":"pkg.zip"}]}]`)
		case "github.com/superquail/off/releases/download/v1.1.0/pkg.zip":
			w.Write(offZipV2)
		case "github.com/example/third/releases/download/v1.1.0/pkg.zip":
			w.Write(thirdZipV2)
		case "github.com/example/lua/releases/download/v1.1.0/pkg.zip":
			w.Write(luaZipV2)
		default:
			t.Errorf("unexpected HTTP request: %s %s", req.Host, req.URL)
			http.NotFound(w, req)
		}
	})

	h.checkPluginUpdates(true)

	// 1. Declining the single consolidated confirmation leaves all plugins at v1.0.0.
	var mu sync.Mutex
	var prompts []string
	approve := false
	h.confirmDialog = func(title, body string, done func(bool)) {
		mu.Lock()
		prompts = append(prompts, title+"\n"+body)
		ok := approve
		mu.Unlock()
		done(ok)
	}
	h.UpdateAllPlugins()
	mu.Lock()
	count := len(prompts)
	promptBody := prompts[0]
	mu.Unlock()
	if count != 1 {
		t.Fatalf("expected 1 consolidated confirmation dialog, got %d", count)
	}
	if !strings.Contains(promptBody, "ThirdDLL") || !strings.Contains(promptBody, "network.http") || strings.Contains(promptBody, "Official") {
		t.Fatalf("consolidated confirmation body = %q", promptBody)
	}
	for _, id := range []string{offID, thirdID, luaID} {
		if info := installInfo(h, id); info.Version != "1.0.0" {
			t.Fatalf("declined batch update modified %s to %+v", id, info)
		}
	}

	// 2. Approving the single consolidated confirmation updates all 3 and records trust/grants atomically.
	mu.Lock()
	prompts = nil
	approve = true
	mu.Unlock()
	h.UpdateAllPlugins()
	mu.Lock()
	count = len(prompts)
	mu.Unlock()
	if count != 1 || h.pluginInstall.failed {
		t.Fatalf("approved batch update prompts=%d status=%+v", count, h.pluginInstall)
	}
	if info := installInfo(h, luaID); info.Version != "1.1.0" || info.State != "running" || len(info.GrantedPermissions) != 1 || info.GrantedPermissions[0] != "network.http" {
		t.Fatalf("approved batch update lua info = %+v", info)
	}
	if info := installInfo(h, thirdID); info.Version != "1.1.0" || info.CanUpdate || (runnable && info.State != "running") {
		t.Fatalf("approved batch update third-party info = %+v", info)
	}
	if info := installInfo(h, offID); info.Version != "1.1.0" || info.CanUpdate || (runnable && info.State != "running") {
		t.Fatalf("approved batch update official info = %+v", info)
	}
}

func TestSinglePluginUpdateRejectsIncompatibleHostVersion(t *testing.T) {
	h := newInstallHost(t)
	h.releaseVersion = "0.2.0"
	const id = "example.needs-newer-host"
	m := serviceManifest(id, "", "")
	pkg := installFixture(t, filepath.Join(t.TempDir(), "v1"), m, []byte(`return function(req) return {requestId=req.requestId, ok=true} end`))
	if err := h.commitPluginInstall(plugininstall.StagedPlugin{
		Package: pkg, Source: plugininstall.SourceSpec{URL: "https://github.com/example/minhost", Owner: "example", Repo: "minhost"},
		RefOrTag: "v1.0.0", AssetName: "pkg.zip",
	}); err != nil {
		t.Fatal(err)
	}
	v2Zip := buildHostTestZip(t,
		hostZipEntry{"manifest.json", `{"id":"example.needs-newer-host","name":"MinHost","version":"2.0.0","minHostVersion":"9.0.0","schemaVersion":2,"hostApiVersion":2,"runtime":"lua","entry":"plugin.lua"}`},
		hostZipEntry{"plugin.lua", `return function(req) return {requestId=req.requestId, ok=true} end`},
	)
	h.pluginHTTPClient = hostTLSClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.Host + req.URL.Path {
		case "api.github.com/repos/example/minhost/releases":
			fmt.Fprint(w, `[{"tag_name":"v2.0.0","assets":[{"name":"pkg.zip"}]}]`)
		case "github.com/example/minhost/releases/download/v2.0.0/pkg.zip":
			w.Write(v2Zip)
		default:
			http.NotFound(w, req)
		}
	})
	h.checkPluginUpdates(true)
	h.UpdatePlugin(id)
	if !h.pluginInstall.failed || !strings.Contains(h.pluginInstall.english, "9.0.0") || installInfo(h, id).Version != "1.0.0" {
		t.Fatalf("minHostVersion update status = %+v, info = %+v", h.pluginInstall, installInfo(h, id))
	}

	// Manual update check hitting GitHub HTTP 429 displays the concise rate-limit notice.
	h.pluginHTTPClient = hostTLSClient(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	h.checkPluginUpdates(true)
	if !h.pluginInstall.failed || !strings.Contains(h.pluginInstall.english, "rate limit") || !strings.Contains(h.pluginInstall.chinese, "请求受限") {
		t.Fatalf("rate-limit update banner = %+v", h.pluginInstall)
	}
}
