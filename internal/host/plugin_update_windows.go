package host

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"quailcrate/internal/diagnostic"
	"quailcrate/internal/plugininstall"
	"quailcrate/internal/plugins"
	"quailcrate/internal/store"
	"quailcrate/internal/update"
)

const (
	pluginUpdateCheckSetting  = "plugins.lastAutomaticUpdateCheck"
	defaultPluginCheckEvery   = 24 * time.Hour
	defaultPluginStartupDelay = 45 * time.Second
)

type stagedUpdateCandidate struct {
	id                 string
	old                plugins.Package
	staged             plugininstall.StagedPlugin
	pref               store.Preference
	trust              store.NativeTrust
	needsNativeConfirm bool
	needsGrantConfirm  bool
	newGrants          []string
}

func (h *Host) pluginUpdateCheckInterval() time.Duration {
	if h.pluginCheckEvery > 0 {
		return h.pluginCheckEvery
	}
	return defaultPluginCheckEvery
}

func (h *Host) wakePluginUpdateCheck() {
	if h.pluginCheckWake != nil {
		select {
		case h.pluginCheckWake <- struct{}{}:
		default:
		}
	}
}

func (h *Host) cancelActivePluginCheck() {
	h.mu.Lock()
	cancel := h.pluginCheckCancel
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (h *Host) pluginUpdateLoop() {
	startupDelay := defaultPluginStartupDelay
	if h.pluginCheckEvery > 0 && h.pluginCheckEvery < startupDelay {
		startupDelay = h.pluginCheckEvery
	}
	delayTimer := time.NewTimer(startupDelay)
	select {
	case <-h.ctx.Done():
		delayTimer.Stop()
		return
	case <-delayTimer.C:
	case <-h.pluginCheckWake:
		delayTimer.Stop()
	}

	var lastAuto time.Time
	if stamp, err := h.db.Setting(h.ctx, pluginUpdateCheckSetting, ""); err == nil && stamp != "" {
		lastAuto, _ = time.Parse(time.RFC3339Nano, stamp)
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for h.ctx.Err() == nil {
		now := time.Now()
		interval := h.pluginUpdateCheckInterval()
		if lastAuto.IsZero() || now.Before(lastAuto) || now.Sub(lastAuto) >= interval {
			h.mu.Lock()
			busy := h.pluginInstall.busy || h.pluginInstall.checking
			h.mu.Unlock()
			if !busy {
				installed, err := h.db.AllInstalledPlugins(h.ctx)
				if err == nil && hasTrackablePlugins(installed) {
					lastAuto = now
					h.checkPluginUpdates(false)
				} else if err == nil {
					lastAuto = now
				}
			}
		}
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
		case <-h.pluginCheckWake:
		}
	}
}

func hasTrackablePlugins(installed map[string]store.InstalledPlugin) bool {
	for _, meta := range installed {
		if meta.SourceURL != "" {
			return true
		}
	}
	return false
}

func (h *Host) CheckPluginUpdatesNow() {
	h.mu.Lock()
	if h.pluginInstall.busy || h.pluginInstall.checking || h.ctx.Err() != nil {
		h.mu.Unlock()
		return
	}
	h.pluginInstall.checking = true
	h.pluginInstall.failed = false
	h.pluginInstall.english = "Checking for plugin updates…"
	h.pluginInstall.chinese = "正在检查插件更新…"
	h.mu.Unlock()
	h.publish()
	go h.checkPluginUpdates(true)
}

func (h *Host) checkPluginUpdates(manual bool) {
	h.pluginCheckMu.Lock()
	defer h.pluginCheckMu.Unlock()

	h.mu.Lock()
	if h.ctx.Err() != nil {
		h.pluginInstall.checking = false
		h.mu.Unlock()
		return
	}
	if !manual && (h.pluginInstall.busy || h.pluginInstall.checking) {
		h.mu.Unlock()
		return
	}
	h.pluginInstall.checking = true
	ctx, cancel := context.WithCancel(h.ctx)
	h.pluginCheckCancel = cancel
	client := h.pluginHTTPClient
	h.mu.Unlock()
	defer func() {
		cancel()
		h.mu.Lock()
		h.pluginCheckCancel = nil
		h.pluginInstall.checking = false
		h.mu.Unlock()
		if h.ctx.Err() == nil {
			h.publish()
		}
	}()

	installed, err := h.db.AllInstalledPlugins(ctx)
	if err != nil {
		if manual && h.ctx.Err() == nil {
			h.pluginChangeResult(err, "", "")
		} else {
			h.log.Warn("read installed plugins for update check", "error", diagnostic.English(err))
		}
		return
	}
	discovered := h.pluginCatalog.Discover(h.bundledDir, h.userDir)
	byID := make(map[string]plugins.Package, len(discovered))
	for _, pkg := range discovered {
		if pkg.Err == nil && !pkg.Bundled {
			byID[pkg.Manifest.ID] = pkg
		}
	}
	var sources []plugininstall.InstalledSource
	for id, meta := range installed {
		pkg, ok := byID[id]
		if !ok || meta.SourceURL == "" || meta.InstalledVersion != pkg.Manifest.Version {
			continue
		}
		sources = append(sources, plugininstall.InstalledSource{
			ID:               id,
			SourceURL:        meta.SourceURL,
			RepoOwner:        meta.RepoOwner,
			RepoName:         meta.RepoName,
			RefOrTag:         meta.RefOrTag,
			AssetName:        meta.AssetName,
			InstalledVersion: pkg.Manifest.Version,
			Runtime:          pkg.Manifest.Runtime,
			CheckETag:        meta.CheckETag,
		})
	}
	if len(sources) == 0 {
		if manual && h.ctx.Err() == nil {
			h.setPluginBanner(false, "No GitHub-installed plugins to check.", "暂无可检查更新的 GitHub 插件。")
		}
		return
	}

	results := plugininstall.CheckUpdatesBatch(ctx, client, sources)
	if ctx.Err() != nil {
		return
	}

	nowUnix := time.Now().Unix()
	var succeeded int
	var firstErr error
	for _, src := range sources {
		res := results[src.ID]
		if !res.Check.Trackable {
			continue
		}
		if res.Err != nil {
			h.log.Warn("check plugin update", "plugin", src.ID, "error", diagnostic.English(res.Err))
			if firstErr == nil {
				firstErr = res.Err
			}
			continue
		}
		succeeded++
		prev := installed[src.ID]
		updateRec := store.PluginUpdateCheck{
			ID:                       src.ID,
			ExpectedInstalledVersion: src.InstalledVersion,
			ExpectedSourceURL:        src.SourceURL,
			Official:                 res.Check.Official,
			CheckETag:                res.Check.ETag,
			AvailableVersion:         res.Check.AvailableVersion,
			AvailableRef:             res.Check.AvailableRef,
			AvailableAsset:           res.Check.AvailableAsset,
			CheckedAt:                nowUnix,
		}
		if res.Check.NotModified {
			if update.Newer(prev.AvailableVersion, src.InstalledVersion) {
				updateRec.AvailableVersion = prev.AvailableVersion
				updateRec.AvailableRef = prev.AvailableRef
				updateRec.AvailableAsset = prev.AvailableAsset
			} else {
				updateRec.AvailableVersion = ""
				updateRec.AvailableRef = ""
				updateRec.AvailableAsset = ""
			}
		} else {
			h.mu.Lock()
			if h.pluginChecksumCache == nil {
				h.pluginChecksumCache = make(map[string]bool)
			}
			if res.Check.AvailableVersion != "" {
				h.pluginChecksumCache[src.ID+"@"+res.Check.AvailableVersion] = res.Check.HasChecksum
			}
			h.mu.Unlock()
		}
		if err := h.db.UpdatePluginCheck(h.ctx, updateRec); err != nil {
			h.log.Warn("save plugin update check", "plugin", src.ID, "error", diagnostic.English(err))
		}
	}
	if err := h.db.SetSetting(h.ctx, pluginUpdateCheckSetting, time.Now().UTC().Format(time.RFC3339Nano)); err != nil && h.ctx.Err() == nil {
		h.log.Warn("save automatic plugin check timestamp", "error", diagnostic.English(err))
	}

	updatesCount := h.syncPluginUpdateInfo()
	if !manual || ctx.Err() != nil {
		return
	}
	h.mu.Lock()
	busyNow := h.pluginInstall.busy
	h.mu.Unlock()
	if busyNow {
		return
	}
	if succeeded == 0 && firstErr != nil {
		var installErr *plugininstall.Error
		if errors.As(firstErr, &installErr) && installErr.Code == plugininstall.ErrorRateLimit {
			h.setPluginBanner(true,
				"GitHub’s API rate limit was reached. Please try again later.",
				"GitHub 接口请求受限，请稍后再试。")
			return
		}
		h.setPluginBanner(true, pluginChangeError(firstErr, "en-US"), pluginChangeError(firstErr, "zh-CN"))
		return
	}
	if updatesCount > 0 {
		h.setPluginBanner(false,
			fmt.Sprintf("Found updates for %d plugin(s).", updatesCount),
			fmt.Sprintf("发现 %d 个插件可更新。", updatesCount))
		return
	}
	if firstErr != nil {
		h.setPluginBanner(true, pluginChangeError(firstErr, "en-US"), pluginChangeError(firstErr, "zh-CN"))
		return
	}
	h.setPluginBanner(false, "All plugins are up to date.", "所有插件均为最新版本。")
}

func (h *Host) setPluginBanner(failed bool, english, chinese string) {
	h.mu.Lock()
	h.pluginInstall.failed = failed
	h.pluginInstall.english = english
	h.pluginInstall.chinese = chinese
	h.mu.Unlock()
}

// syncPluginUpdateInfo refreshes in-memory AvailableVersion, CanUpdate, and Official flags from SQLite.
func (h *Host) syncPluginUpdateInfo() int {
	installed, err := h.db.AllInstalledPlugins(h.ctx)
	if err != nil {
		h.log.Warn("reload installed plugin updates", "error", diagnostic.English(err))
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	updatesCount := 0
	for id, rec := range h.records {
		avail, canUpdate, official := resolvedPluginUpdateMeta(rec.pkg, installed[id])
		rec.info.AvailableVersion = avail
		rec.info.CanUpdate = canUpdate
		rec.info.Official = official
		rec.info.FullSystemAccess = isThirdPartyNative(rec.pkg, official)
		if canUpdate {
			updatesCount++
		}
	}
	return updatesCount
}

func resolvedPluginUpdateMeta(pkg plugins.Package, meta store.InstalledPlugin) (availableVersion string, canUpdate, official bool) {
	if pkg.Bundled || meta.ID == "" {
		return "", false, false
	}
	if meta.InstalledVersion == pkg.Manifest.Version {
		official = meta.Official || plugininstall.IsOfficialSource(meta.RepoOwner, meta.AssetName == "")
	}
	if meta.AvailableVersion != "" && update.Newer(meta.AvailableVersion, pkg.Manifest.Version) {
		availableVersion = meta.AvailableVersion
		canUpdate = true
	}
	return availableVersion, canUpdate, official
}

func (h *Host) UpdatePlugin(id string) {
	h.runPluginUpdates([]string{id}, false)
}

func (h *Host) UpdateAllPlugins() {
	h.runPluginUpdates(nil, true)
}

func (h *Host) runPluginUpdates(targetIDs []string, batch bool) {
	if !h.beginPluginChangeMode(false, true) {
		return
	}
	h.cancelActivePluginCheck()
	h.pluginCheckMu.Lock()
	h.pluginCheckMu.Unlock()

	installed, err := h.db.AllInstalledPlugins(h.ctx)
	if err != nil {
		h.pluginChangeResult(err, "", "")
		return
	}

	type updateJob struct {
		id          string
		displayName string
		meta        store.InstalledPlugin
		pkg         plugins.Package
	}
	var jobs []updateJob
	h.mu.Lock()
	if batch {
		var ids []string
		for id, rec := range h.records {
			if rec.info.CanUpdate {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		for _, id := range ids {
			rec := h.records[id]
			meta := installed[id]
			if meta.ID != "" && meta.AvailableVersion != "" && update.Newer(meta.AvailableVersion, rec.pkg.Manifest.Version) {
				jobs = append(jobs, updateJob{id: id, displayName: rec.info.Name, meta: meta, pkg: rec.pkg})
			}
		}
	} else if len(targetIDs) == 1 {
		id := targetIDs[0]
		if rec := h.records[id]; rec != nil {
			meta := installed[id]
			if meta.ID != "" && meta.AvailableVersion != "" && update.Newer(meta.AvailableVersion, rec.pkg.Manifest.Version) {
				jobs = append(jobs, updateJob{id: id, displayName: rec.info.Name, meta: meta, pkg: rec.pkg})
			}
		}
	}
	client := h.pluginHTTPClient
	checksumCache := make(map[string]bool, len(h.pluginChecksumCache))
	for k, v := range h.pluginChecksumCache {
		checksumCache[k] = v
	}
	h.mu.Unlock()

	if len(jobs) == 0 {
		h.pluginChangeResult(errPluginMissing, "", "")
		return
	}

	installer := plugininstall.Installer{
		CacheDir:    h.cacheDir,
		HostVersion: h.releaseVersion,
		Client:      client,
		Logger:      h.log,
	}
	var stagedItems []stagedUpdateCandidate
	defer func() {
		for _, item := range stagedItems {
			if item.staged.Cleanup != nil {
				item.staged.Cleanup()
			}
		}
	}()

	var skippedCount int
	var firstErr error
	for idx, job := range jobs {
		if h.ctx.Err() != nil {
			h.pluginChangeResult(h.ctx.Err(), "", "")
			return
		}
		if batch {
			h.publishPluginChange(pluginInstallStatus{
				busy: true, updating: true,
				english: fmt.Sprintf("Downloading updates (%d/%d): %s…", idx+1, len(jobs), job.displayName),
				chinese: fmt.Sprintf("正在下载更新 (%d/%d)：%s…", idx+1, len(jobs), job.displayName),
			})
		} else {
			h.publishPluginChange(pluginInstallStatus{
				busy: true, updating: true,
				english: fmt.Sprintf("Downloading update for %s…", job.displayName),
				chinese: fmt.Sprintf("正在下载「%s」的更新…", job.displayName),
			})
		}

		src := plugininstall.InstalledSource{
			ID:               job.id,
			SourceURL:        job.meta.SourceURL,
			RepoOwner:        job.meta.RepoOwner,
			RepoName:         job.meta.RepoName,
			RefOrTag:         job.meta.RefOrTag,
			AssetName:        job.meta.AssetName,
			InstalledVersion: job.pkg.Manifest.Version,
			Runtime:          job.pkg.Manifest.Runtime,
			CheckETag:        job.meta.CheckETag,
		}
		hasChecksum := checksumCache[job.id+"@"+job.meta.AvailableVersion]
		staged, err := installer.StageUpdate(h.ctx, src, job.meta.AvailableRef, job.meta.AvailableAsset, hasChecksum)
		if err != nil {
			if !batch {
				h.pluginChangeResult(err, "", "")
				return
			}
			h.log.Warn("stage plugin update", "plugin", job.id, "error", diagnostic.English(err))
			skippedCount++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		pref, err := h.db.Preference(h.ctx, job.id)
		if err != nil {
			staged.Cleanup()
			h.pluginChangeResult(err, "", "")
			return
		}
		trust, err := h.db.NativeTrust(h.ctx, job.id)
		if err != nil {
			staged.Cleanup()
			h.pluginChangeResult(err, "", "")
			return
		}
		requested := plugins.RequestedGrants(staged.Package.Manifest)
		newGrants := addedGrants(pref.Grants, requested)
		needsNative := pref.Exists && pref.Enabled && !staged.Official &&
			staged.Package.Manifest.Runtime == "dll" && (!trust.Exists || trust.SHA256 != staged.Package.NativeDigest)
		needsGrants := pref.Exists && pref.Enabled && len(newGrants) > 0
		stagedItems = append(stagedItems, stagedUpdateCandidate{
			id:                 job.id,
			old:                job.pkg,
			staged:             staged,
			pref:               pref,
			trust:              trust,
			needsNativeConfirm: needsNative,
			needsGrantConfirm:  needsGrants,
			newGrants:          newGrants,
		})
	}

	if len(stagedItems) == 0 {
		if firstErr != nil {
			h.pluginChangeResult(firstErr, "", "")
		} else {
			h.pluginChangeResult(errPluginMissing, "", "")
		}
		return
	}

	// Consolidate all required trust/permission confirmations into at most ONE modal dialog.
	var confirmItems []stagedUpdateCandidate
	for _, item := range stagedItems {
		if item.needsNativeConfirm || item.needsGrantConfirm {
			confirmItems = append(confirmItems, item)
		}
	}
	if len(confirmItems) > 0 {
		locale := h.currentLocale()
		title, body := formatBatchUpdateConfirmation(locale, confirmItems)
		if !h.confirmPluginChange(title, body) {
			h.pluginChangeResult(errPluginDeclined, "", "")
			return
		}
	}

	h.publishPluginChange(pluginInstallStatus{
		busy: true, updating: true,
		english: "Installing plugin updates…",
		chinese: "正在应用插件更新…",
	})

	updatedCount, commitErr := h.commitStagedUpdateBatch(stagedItems)
	if commitErr != nil {
		h.pluginChangeResult(commitErr, "", "")
		return
	}
	if !batch {
		m := stagedItems[0].staged.Package.Manifest
		h.pluginChangeResult(nil,
			fmt.Sprintf("Updated %s to v%s.", m.DisplayName("en-US"), m.Version),
			fmt.Sprintf("已将 %s 更新至 v%s。", m.DisplayName("zh-CN"), m.Version))
		return
	}
	if skippedCount > 0 {
		h.pluginChangeResult(nil,
			fmt.Sprintf("Updated %d plugin(s); %d skipped due to errors or host version requirements.", updatedCount, skippedCount),
			fmt.Sprintf("已更新 %d 个插件，另有 %d 个因错误或主程序版本要求而跳过。", updatedCount, skippedCount))
		return
	}
	h.pluginChangeResult(nil,
		fmt.Sprintf("Updated %d plugin(s).", updatedCount),
		fmt.Sprintf("已更新 %d 个插件。", updatedCount))
}

func (h *Host) commitStagedUpdateBatch(items []stagedUpdateCandidate) (int, error) {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if err := h.ctx.Err(); err != nil {
		return 0, err
	}
	defer h.scanLocked()

	updated := 0
	for _, item := range items {
		old, err := h.installedPackage(item.id)
		if err != nil {
			return updated, err
		}
		if old.Dir == "" {
			return updated, errPluginMissing
		}
		if old.Manifest.Version != item.old.Manifest.Version {
			return updated, errPluginChanged
		}
		if item.needsNativeConfirm || item.needsGrantConfirm {
			pref, err := h.db.Preference(h.ctx, item.id)
			if err != nil {
				return updated, err
			}
			trust, err := h.db.NativeTrust(h.ctx, item.id)
			if err != nil {
				return updated, err
			}
			if pref.Enabled != item.pref.Enabled || !sameGrants(pref.Grants, item.pref.Grants) || trust.SHA256 != item.trust.SHA256 {
				return updated, errPluginChanged
			}
		}
		target, err := pluginChild(h.userDir, item.id)
		if err != nil {
			return updated, err
		}
		var legacy string
		path, err := h.installedPackagePath(old.Dir)
		if err != nil {
			return updated, err
		}
		if !strings.EqualFold(path, target) {
			legacy = path
		}
		if err := h.stopPluginForChange(item.id); err != nil {
			return updated, err
		}
		opts := store.InstallCommitOptions{}
		nowUnix := time.Now().Unix()
		if item.staged.Official && item.staged.Package.Manifest.Runtime == "dll" {
			opts.TrustDigest = item.staged.Package.NativeDigest
			opts.TrustedAt = nowUnix
		} else if item.needsNativeConfirm {
			opts.TrustDigest = item.staged.Package.NativeDigest
			opts.TrustedAt = nowUnix
		}
		requested := plugins.RequestedGrants(item.staged.Package.Manifest)
		if item.needsGrantConfirm {
			opts.SetPref = true
			opts.Enabled = true
			opts.Grants = requested
		} else if item.pref.Exists && item.pref.Enabled && !sameGrants(item.pref.Grants, requested) && len(addedGrants(item.pref.Grants, requested)) == 0 {
			opts.SetPref = true
			opts.Enabled = true
			opts.Grants = requested
		}
		if err := h.commitStagedPackageLocked(item.staged, target, legacy, opts); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

func addedGrants(existing, requested []string) []string {
	var added []string
	for _, g := range requested {
		if !slices.Contains(existing, g) {
			added = append(added, g)
		}
	}
	return added
}

func formatBatchUpdateConfirmation(locale string, items []stagedUpdateCandidate) (string, string) {
	if len(items) == 1 {
		item := items[0]
		name := item.staged.Package.Manifest.DisplayName(locale)
		title := fmt.Sprintf(text(locale, "Confirm update for %s", "确认更新「%s」"), name)
		var b strings.Builder
		b.WriteString(fmt.Sprintf("%s  v%s → v%s\n\n", name, item.old.Manifest.Version, item.staged.Package.Manifest.Version))
		if item.needsNativeConfirm {
			b.WriteString(formatNativeRiskWarning(locale, item.staged.Package.EntrySHA256, true, item.newGrants))
			return title, b.String()
		}
		b.WriteString(text(locale,
			"This update requests additional permissions:\n",
			"本次更新申请了以下新增权限：\n"))
		b.WriteString(formatGrantDescriptions(locale, item.newGrants))
		return title, b.String()
	}

	title := fmt.Sprintf(text(locale, "Confirm updates for %d plugins", "确认更新 %d 个插件"), len(items))
	var b strings.Builder
	b.WriteString(text(locale,
		"The following enabled plugins have security or permission changes:\n\n",
		"以下已启用插件在新版本中包含二进制变更或新增权限：\n\n"))
	sort.SliceStable(items, func(i, j int) bool { return items[i].id < items[j].id })
	for _, item := range items {
		name := item.staged.Package.Manifest.DisplayName(locale)
		b.WriteString(fmt.Sprintf("• %s (v%s → v%s)\n", name, item.old.Manifest.Version, item.staged.Package.Manifest.Version))
		if item.needsNativeConfirm {
			shaPrefix := item.staged.Package.EntrySHA256
			if len(shaPrefix) > 16 {
				shaPrefix = shaPrefix[:16] + "..."
			}
			b.WriteString(text(locale,
				"  Third-party native DLL (full system access) · SHA-256: "+shaPrefix+"\n",
				"  第三方原生 DLL（完全系统权限） · SHA-256: "+shaPrefix+"\n"))
		}
		if item.needsGrantConfirm {
			b.WriteString(text(locale, "  New permissions: ", "  新增权限："))
			b.WriteString(strings.Join(item.newGrants, ", "))
			b.WriteString("\n")
		}
	}
	return title, strings.TrimSpace(b.String())
}
