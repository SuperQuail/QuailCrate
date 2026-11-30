package host

import (
	"os"
	"strings"
	"time"

	"quailcrate/internal/diagnostic"
	"quailcrate/internal/plugininstall"
	"quailcrate/internal/plugins"
	"quailcrate/internal/store"
	"quailcrate/internal/update"
)

// ConfigureSeeds sets the directory containing prepackaged plugin seeds (index.json + <id>.zip).
func (h *Host) ConfigureSeeds(dir string) {
	h.mu.Lock()
	h.seedsDir = dir
	h.mu.Unlock()
}

func (h *Host) reconcileSeeds() {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	h.reconcileSeedsLocked()
}

func (h *Host) reconcileSeedsLocked() {
	if h.ctx.Err() != nil {
		return
	}
	h.mu.Lock()
	seedsDir := h.seedsDir
	h.mu.Unlock()
	if seedsDir == "" || h.userDir == "" || h.cacheDir == "" {
		return
	}
	entries, err := plugininstall.LoadSeedIndex(seedsDir)
	if err != nil {
		h.log.Warn("read bundled plugin seeds", "dir", seedsDir, "error", diagnostic.English(err))
		return
	}
	if len(entries) == 0 {
		return
	}

	bundledIDs := make(map[string]bool)
	for _, pkg := range h.pluginCatalog.Discover(h.bundledDir, "") {
		if pkg.Manifest.ID != "" {
			bundledIDs[pkg.Manifest.ID] = true
		}
	}
	userByID := make(map[string][]plugins.Package)
	for _, pkg := range h.pluginCatalog.Discover("", h.userDir) {
		if pkg.Manifest.ID != "" {
			userByID[pkg.Manifest.ID] = append(userByID[pkg.Manifest.ID], pkg)
		}
	}
	seededMap, err := h.db.AllSeededPlugins(h.ctx)
	if err != nil {
		h.log.Warn("read seeded plugin records", "error", diagnostic.English(err))
		return
	}

	installer := plugininstall.Installer{CacheDir: h.cacheDir, HostVersion: h.releaseVersion, Logger: h.log}
	for _, entry := range entries {
		if h.ctx.Err() != nil {
			return
		}
		if bundledIDs[entry.ID] {
			h.log.Warn("skip seeded plugin conflicting with bundled plugin", "plugin", entry.ID)
			continue
		}
		matches := userByID[entry.ID]
		if len(matches) > 1 {
			h.log.Warn("skip seeded plugin due to multiple installed folders", "plugin", entry.ID)
			continue
		}
		if len(matches) == 0 {
			if seededMap[entry.ID].Uninstalled {
				continue
			}
			staged, err := installer.StageSeed(h.ctx, seedsDir, entry)
			if err != nil {
				h.log.Warn("stage seeded plugin", "plugin", entry.ID, "error", diagnostic.English(err))
				continue
			}
			err = h.installSeededPackageLocked(staged, plugins.Package{}, entry.DefaultEnabled)
			staged.Cleanup()
			if err != nil {
				h.log.Warn("install seeded plugin", "plugin", entry.ID, "error", diagnostic.English(err))
			}
			continue
		}

		old := matches[0]
		if old.Err == nil && !update.Newer(entry.Tag, old.Manifest.Version) {
			continue
		}
		staged, err := installer.StageSeed(h.ctx, seedsDir, entry)
		if err != nil {
			h.log.Warn("stage seeded plugin upgrade", "plugin", entry.ID, "error", diagnostic.English(err))
			continue
		}
		if old.Err == nil && !update.Newer(staged.Package.Manifest.Version, old.Manifest.Version) {
			staged.Cleanup()
			continue
		}
		err = h.installSeededPackageLocked(staged, old, entry.DefaultEnabled)
		staged.Cleanup()
		if err != nil {
			h.log.Warn("upgrade seeded plugin", "plugin", entry.ID, "error", diagnostic.English(err))
		}
	}
}

func (h *Host) installSeededPackageLocked(staged plugininstall.StagedPlugin, old plugins.Package, defaultEnabled bool) error {
	m := staged.Package.Manifest
	target, err := pluginChild(h.userDir, m.ID)
	if err != nil {
		return err
	}
	var legacy string
	if old.Dir != "" {
		path, err := h.installedPackagePath(old.Dir)
		if err != nil {
			return err
		}
		if !strings.EqualFold(path, target) {
			legacy = path
		}
	}
	if old.Dir == "" || legacy != "" {
		if _, err := os.Lstat(target); err == nil {
			return errPluginClash
		} else if !errorsIsNotExist(err) {
			return err
		}
	}
	if err := os.MkdirAll(h.userDir, 0700); err != nil {
		return err
	}
	if err := h.stopPluginForChange(m.ID); err != nil {
		return err
	}
	pref, err := h.db.Preference(h.ctx, m.ID)
	if err != nil {
		return err
	}
	opts := store.InstallCommitOptions{
		Fresh:       old.Dir == "",
		SeedVersion: m.Version,
	}
	if staged.Official && m.Runtime == "dll" {
		opts.TrustDigest = staged.Package.NativeDigest
		opts.TrustedAt = time.Now().Unix()
	}
	requested := plugins.RequestedGrants(m)
	if !pref.Exists {
		if defaultEnabled {
			opts.SetPref = true
			opts.Enabled = true
			opts.Grants = requested
		}
	} else if pref.Enabled && staged.Official && !sameGrants(pref.Grants, requested) && len(addedGrants(pref.Grants, requested)) == 0 {
		opts.SetPref = true
		opts.Enabled = true
		opts.Grants = requested
	}
	return h.commitStagedPackageLocked(staged, target, legacy, opts)
}

func errorsIsNotExist(err error) bool {
	return os.IsNotExist(err)
}
