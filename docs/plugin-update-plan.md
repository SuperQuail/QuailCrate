# 插件更新与随包预置种子（Seeded Plugins）设计方案

状态：已实现  
关联文档：[GitHub 插件安装实现计划](plugin-github-install-plan.md) · [插件双层运行时规划](plugin-runtime-tiering-plan.md) · [公共插件 API v1](../pluginapi/v1/README.CN.md)

---

## 1. 背景与设计目标

随着复杂原生 DLL 插件（如 `SuperQuail/quailcrate-music`）从宿主主仓库拆分为独立仓库，我们需要同时解决两个核心问题：

1. **构建提速与开箱即用兼得（随包预置种子 Seed）**：体积大、编译慢的官方 DLL 插件独立拆库维护，日常开发与测试宿主时无需重复编译；但在打包正式版宿主时，支持按需将指定官方插件的预编译 Release ZIP 作为“种子（Seed）”打入安装包，用户首次启动即自动释放到 `./data/user-plugins/`，获得与内置插件一致的开箱即用体验。
2. **脱离宿主发版的独立热更新闭环**：无论是随包预装释放的官方插件，还是用户手动从 GitHub 安装的第三方插件，当插件单独发布新版本而宿主本体未更新时，均支持在「设置 → 插件」中低配额自动检查更新、单插件更新与**一键全部更新（无连环弹窗）**。

### 1.1 架构铁律遵循
- **纯 Go 实现（`CGO_ENABLED=0`）**：完全复用标准库 `net/http`、`archive/zip`、`crypto/sha256` 与现有 SQLite/Gio/Win32 组件，不依赖外部 CLI。
- **本地闭环存储**：运行时释放的插件位于 `./data/user-plugins/<id>/`，下载与解压缓存位于 `./data/cache/`，更新与种子状态存于 `./data/state.db`，绝不写入 `%LOCALAPPDATA%` 或污染宿主安装目录 `plugins/`（保障宿主安装目录只读兼容与便携版签名清单完整性）。
- **命名空间边界清晰**：`quailcrate.*` 继续专供宿主 `plugins/` 目录下的内置核心 Lua 插件；独立拆库的官方插件使用 `superquail.*`（如 `superquail.music`），既避免目录重名冲突，又能通过官方仓库来源识别享受第一方信任体验。

---

## 2. 随包预置种子机制（Seeded Official Plugins）

### 2.1 声明式种子清单 `plugins/seeds.json`
在仓库 `plugins/seeds.json` 中维护需要随宿主安装包预置的拆库官方插件列表（支持空数组 `"seeds": []`）：

```json
{
  "schemaVersion": 1,
  "seeds": [
    {
      "id": "superquail.music",
      "repo": "SuperQuail/quailcrate-music",
      "tag": "v0.1.0-alpha.1",
      "asset": "quailcrate-music-windows-amd64.zip",
      "sha256": "<64位小写十六进制固定SHA-256>",
      "defaultEnabled": true
    }
  ]
}
```

### 2.2 构建期本地缓存拉取（`scripts/build.ps1`）
1. **日常开发零开销**：执行 `go run ./cmd/quailcrate` 或 `go test ./...` 时不编译拆库 C++/前端源码，也不触发网络下载。
2. **打包期确定性拉取与缓存**：执行 `.\scripts\build.ps1`（非 `-VerifyOnly`）且 `seeds` 非空时：
   - 计算缓存路径 `./build/seed-cache/<id>-<tag>-<sha256前16位>.zip`（CI 可持久化缓存该目录）；
   - **缓存命中**：校验本地缓存文件 SHA-256 与清单一致后，**0 网络耗时**直接拷入 `$stage/seeds/<id>.zip`；
   - **缓存未命中**：从 `https://github.com/<repo>/releases/download/<tag>/<asset>` 下载，强制校验 SHA-256 严格匹配 `seeds.json` 中的 `sha256`（不匹配立即报错中断构建，防止供应链篡改），写入缓存并拷入 `$stage/seeds/<id>.zip`；
   - 生成精简索引 `$stage/seeds/index.json`（含 `id`、`repo`、`tag`、`asset`、`sha256`、`defaultEnabled`）。
3. **宿主自更新与安装包天然兼容**：
   - 便携版签名工具 `WritePortableManifest` 会自动遍历并签名 `$stage/seeds/` 下的全部文件；
   - NSIS 安装包 `setup.nsi` 会随 `${STAGE}\*.*` 一并部署 `seeds/` 目录。

### 2.3 启动期幂等释放状态机（防降级、尊重用户卸载）
宿主启动在首次 `Host.scan()` 前，读取可执行文件同级 `seeds/index.json`（若不存在则跳过），结合 SQLite `seeded_plugins` 表执行幂等协调：

```mermaid
flowchart TD
    Start["宿主启动读取 seeds/index.json"] --> VerifyZip["校验 seeds/<id>.zip 的 SHA-256"]
    VerifyZip --> LocalCheck{"user-plugins/<id> 是否已存在？"}
    LocalCheck -- "不存在" --> UninstalledCheck{"seeded_plugins 记录 uninstalled == 1？"}
    UninstalledCheck -- "是（用户曾主动卸载）" --> SkipUninstall["跳过释放，尊重用户卸载意愿"]
    UninstalledCheck -- "否（全新首次安装）" --> ExtractNew["安全解压并原子移入 user-plugins/<id>"]
    ExtractNew --> InitMeta["写入 installed_plugins + native_plugin_trust<br/>按 defaultEnabled 初始化偏好 + 记录 seeded_plugins"]
    LocalCheck -- "已存在" --> VersionCmp{"种子版本 > 本地已装版本？"}
    VersionCmp -- "否（本地已是同版或独立更新过更高版）" --> SkipNewer["跳过覆盖，保护用户已升级的新版本"]
    VersionCmp -- "是（宿主升级带来了新版种子）" --> UpgradeSeed["原子替换 user-plugins/<id>，更新版本与 DLL 信任哈希<br/>（保留用户原有的启用/停用开关与私有数据）"]
```

- **卸载闭环**：当用户在「设置 → 插件」中主动卸载某个曾在 `seeded_plugins` 登记过的插件时，`PurgePlugin` 清理插件数据的同时保留 `seeded_plugins(id, uninstalled = 1)` 标记，确保重启宿主不会“流氓重装”。若用户后续通过「从 GitHub 安装…」主动重装该插件，则将 `uninstalled` 重置回 `0`。

---

## 3. `SuperQuail` 官方仓库信任机制（免高危弹窗且防本地篡改）

### 3.1 安全设计原则：下载事务内授信，运行期哈希不裸奔
- **官方来源判定**：插件通过受控 HTTPS 白名单从 GitHub `SuperQuail/*`（`strings.EqualFold(repoOwner, "superquail")`，且为 Release 资产或种子包）下载或随包种子释放。
- **不能跳过运行期哈希校验**：不能仅凭 SQLite 中 `repo_owner = 'superquail'` 就在每次启动时无视磁盘 `.dll` 内容——否则本地目录中的 `.dll` 若被外部恶意替换将无法察觉。
- **事务内自动绑定 `NativeDigest`**：
  1. 在 `SuperQuail/*` 插件完成安全解压并通过 `InspectUserPackage` 算出 `NativeDigest` 后，在 `CommitSwap` 落盘的**同一数据库事务内**，自动将最新 `NativeDigest` 写入 `native_plugin_trust` 表；
  2. **用户体验效果**：
     - 拆库插件仓库 CI **零额外配置**（无需维护独立插件签名私钥）；
     - 首次启用、随包默认启用或后续一键升级 `SuperQuail/*` 原生 DLL 插件时，因当前二进制 `NativeDigest` 已在受信安装事务中登记，**全程不弹“第三方高危原生插件”确认框**；
     - 插件列表 UI 将 `SuperQuail/*` 插件标识为 **「官方」(`Official`)** 来源，与未知第三方原生插件清晰区分；
     - 若落盘后磁盘上的 `.dll` / `.exe` 被外部篡改，下次扫描或启动时计算出的 `NativeDigest` 与库内记录不一致，依然会立即停用拦截并弹出二进制变更警告。

---

## 4. 插件更新检查与防限流机制

### 4.1 远端版本探测矩阵（支持全量 GitHub 来源与预发布通道）

无论用户最初是通过仓库主页、`/releases/latest`、指定 `/releases/tag/vX.Y.Z` 还是 `.zip` 下载直链（常用于绕过限流）安装的插件，均统一按所属仓库 `owner/repo` 跟踪同通道更新：

| 安装来源分类 | 探测请求目标 | API 配额消耗 | 候选版本匹配规则 |
| --- | --- | --- | --- |
| **Release 通道**<br>（所有 `dll` / 含 `web/` 插件、发 Release 的 `lua` 插件，含种子释放、Tag 链接与直链安装） | `GET https://api.github.com/repos/{owner}/{repo}/releases?per_page=20`<br>（携带 `If-None-Match: <check_etag>`） | 首次 1 次；<br>未变更返回 `304` **0 次** | 过滤 `!draft` 且含合法 `.zip` 插件资产的 Release，按 `update.CanFollow(tag, localVersion)` 匹配通道（`alpha` 可升更新的 `alpha` 或 `stable`；`stable` 仅升 `stable`），取最高 SemVer |
| **源码分支通道**<br>（无 Release 回退 `HEAD.zip` 或 `/tree/<branch>[/<subdir>]` 的纯 `lua` 插件） | `GET https://raw.githubusercontent.com/{owner}/{repo}/{ref}/[subdir/]manifest.json` | **0 次** | 读取远端 `manifest.json`（上限 `64 KiB`），验证 `id == local.ID` 且 `update.Newer(remote.Version, local.Version)` |
| **不参与更新检查** | 不发起网络请求 | **0 次** | 1. 宿主 `plugins/` 内置插件（`Bundled == true`）<br>2. 手动拷入 `user-plugins/` 无 `installed_plugins` 记录的本地插件<br>3. 明确指向 40 位 Commit SHA 的锁定树链接 |

> **修复现有安装器 Pre-release 盲区**：同步将 `internal/plugininstall` 初次安装 `owner/repo` 时的 Release 解析从 `/releases/latest`（遇到纯 `alpha` 仓库会返回 `404`）升级为 `/releases?per_page=20` 择优（优先最新正式版；若仓库仅有预发布版则选用最新预发布版），确保 `SuperQuail/quailcrate-music` 等处于 `alpha` 阶段的仓库可直接通过 `owner/repo` 安装与更新。

### 4.2 防 GitHub REST API 限流三层保障
1. **持久化 `ETag` 条件请求**：将每次 API 返回的 `ETag` 与解析出的最新候选版本缓存至 SQLite。远端无新 Release 时返回 `304 Not Modified`，不消耗每小时 60 次未认证限额。
2. **同仓库请求合并（Repo Deduplication）**：单次批量检查中，指向同一 `owner/repo` 的多个插件共享同一次 HTTP 响应。
3. **直链下载零 API 消耗**：检查阶段已记录 `available_ref`（Tag）与匹配好的 `available_asset` 文件名；执行更新下载时直接请求 `github.com/{owner}/{repo}/releases/download/{tag}/{asset}`（及可选 `.sha256`），不再请求 `api.github.com`。

---

## 5. 单插件更新与「一键全部更新」交互流程

### 5.1 检查时机
- **后台定时静默检查**：对齐宿主自更新节奏，记录 `settings["plugins.lastAutomaticUpdateCheck"]`；启动后或运行中每满 **24 小时** 在后台静默检查一次（仅更新可升级状态提示，绝不后台静默篡改插件文件）。
- **手动即时检查**：「设置 → 插件」底部提供 **「检查更新」(`Check updates`)** 按钮，忽略间隔立即检查全部可跟踪插件。

### 5.2 「一键全部更新」零连环弹窗设计

```mermaid
flowchart TD
    Trigger["点击单行「更新」或顶栏「全部更新 (N)」"] --> StageAll["阶段 1：后台依次 Stage 下载解压目标包至 cache/<br/>校验 Manifest / ID 一致 / minHostVersion / NativeDigest"]
    StageAll --> FilterCompat["过滤不满足 minHostVersion 的插件（单独汇总提示需先升级宿主）"]
    FilterCompat --> Classify{"阶段 2：检查是否存在需人工确认的变更？"}
    Classify -- "全部属于免确认项：<br/>1. SuperQuail 官方插件且未新增壳层权限<br/>2. 未新增权限的已启用 Lua 插件<br/>3. 当前处于停用态的插件" --> CommitAll["阶段 3（0 弹窗）：持 lifecycle 锁停用目标实例 -> 逐个 CommitSwap 落盘<br/>更新 installed_plugins / native_plugin_trust -> 统一执行一次 scanLocked()"]
    Classify -- "存在 >=1 个需确认项：<br/>（非官方启用态 DLL 二进制变更 / 启用态插件新增权限）" --> SingleModal["合并弹出唯一 1 个汇总确认框（列出涉及插件、新增权限与 SHA-256）"]
    SingleModal -- "用户确认" --> CommitAll
    SingleModal -- "用户取消" --> CleanupAll["清理全部临时 Stage 目录，保持原运行状态不变"]
```

### 5.3 UI 交互布局（「设置 → 插件」）
1. **页面标题栏全局动作区（右上对齐，底部零悬空按钮）**：
   - 与 `插件` 大标题同行右对齐展示轻量图标按钮 `[↻]`（重新扫描）· `[📁]`（打开插件目录）、`[检查更新]`（发现 `N` 个可更新插件时切换为主按钮 **`[全部更新 (N)]` (`Update all (N)`)**）以及 `[+ 从 GitHub 安装]`；窄窗口下自动降级为紧凑双按钮顶条。
2. **分组独立圆角卡片（「已安装」置顶 +「内置组件」分离）**：
   - 同时存在外部安装插件与随包内置组件时，拆分为两张独立的圆角卡片（上方轻量分组标签 `已安装 · N` 与 `内置组件 · M`，右侧标注运行中数量），整页共用外层自然滚动。
3. **等高双行插件项与右侧图标动作**：
   - 标题行内联展示名称、版本号（有更新时高亮为 `v0.1.0 → v0.2.0`）、`官方`、`DLL` 徽标与仓库来源 `owner/repo`；正常启停不再重复显示冗余状态列，`无需权限` 自动留白；
   - 右侧控制轴线垂直居中，依次承载外部插件微图标动作 `[↗]`（主页）· `[🗑]`（卸载）、按需展示的权限抽屉胶囊、**「更新」(`Update`)** 按钮以及启用开关。

---

## 6. 数据库迁移与模块改动清单

### 6.1 `internal/store`（SQLite 迁移 `user_version = 7`）
1. 扩展 `installed_plugins` 表字段：
   ```sql
   ALTER TABLE installed_plugins ADD COLUMN official INTEGER NOT NULL DEFAULT 0;
   ALTER TABLE installed_plugins ADD COLUMN check_etag TEXT NOT NULL DEFAULT '';
   ALTER TABLE installed_plugins ADD COLUMN available_version TEXT NOT NULL DEFAULT '';
   ALTER TABLE installed_plugins ADD COLUMN available_ref TEXT NOT NULL DEFAULT '';
   ALTER TABLE installed_plugins ADD COLUMN available_asset TEXT NOT NULL DEFAULT '';
   ALTER TABLE installed_plugins ADD COLUMN checked_at INTEGER NOT NULL DEFAULT 0;
   ```
2. 新增 `seeded_plugins` 表：
   ```sql
   CREATE TABLE IF NOT EXISTS seeded_plugins (
       id TEXT PRIMARY KEY,
       last_seeded_version TEXT NOT NULL,
       uninstalled INTEGER NOT NULL DEFAULT 0,
       updated_at INTEGER NOT NULL
   );
   ```
3. `PurgePlugin(ctx, id)`：若 `seeded_plugins` 中存在该 `id`，保留该行并将 `uninstalled` 置为 `1`。

### 6.2 `internal/plugininstall`
- `github.go`：升级 Release 列表解析（支持预发布通道与 `ETag` 条件请求），新增 `CheckUpdate(ctx, client, InstalledSource) (UpdateCandidate, error)`（同时覆盖 Release 通道与 `raw.githubusercontent.com` 分支 `manifest.json` 通道，且将 `raw.githubusercontent.com` 加入只读主机白名单）。
- `seed.go`（新建）：解析 `seeds/index.json`、校验种子 `.zip` SHA-256 并安全解压预检。

### 6.3 `scripts/build.ps1`、`scripts/update-seeds.ps1` & `plugins/seeds.json`
- `plugins/seeds.json`：维护随包预装官方插件清单（如 `superquail.diskstat`）及固定 SHA-256；支持通过 `scripts/update-seeds.ps1` 一键从 GitHub Release 同步最新版本与哈希。
- `scripts/build.ps1`：所有模式下离线校验 `plugins/seeds.json` 结构，先跑测试再打包；通过 `-WithSeeds`（`-SignedRelease` 自动启用）按需从 `build/seed-cache` / GitHub 组装 `$stage/seeds/`，日常代码 PR 默认不联网拉取远端种子。

### 6.4 `internal/host`
- `seed_windows.go`（新建）：启动期 `reconcileSeeds()` 幂等释放与升级逻辑；
- `install_windows.go`：
  - 接入 `SuperQuail/*` 官方仓库识别与落盘事务内 `native_plugin_trust` 自动授信；
  - 实现后台 24h 自动更新检查循环、`CheckPluginUpdatesNow()`、`UpdatePlugin(id)` 与批量 `UpdateAllPlugins()`（单次合并确认框）。

### 6.5 `internal/gioui` & `internal/winui`
- `SettingsPlugin` 模型新增 `Official bool`、`AvailableVersion string`、`CanUpdate bool`；
- `SettingsPluginInstall` 新增检查中/更新中状态与可更新计数；
- `SettingsActionKind` 新增 `CheckPluginUpdates`、`UpdatePlugin`、`UpdateAllPlugins`；
- 完善 `zh-CN` / `en-US` 双语状态提示与合并确认框文案。

---

## 7. 分阶段实施与验收测试计划

| 阶段 | 涉及模块 | 验收与自动化测试标准 |
| --- | --- | --- |
| **阶段 1：存储迁移、更新探测引擎与官方源识别** | `internal/store`<br>`internal/plugininstall` | 1. SQLite `v6 -> v7` 迁移与 `seeded_plugins` 卸载记忆测试。<br>2. `httptest` 覆盖：Release 列表 `stable`/`alpha` 通道跟随、`ETag` `304` 缓存命中、同仓库请求合并、Tag/直链安装跟随仓库最新 Release、纯 Lua 分支 `raw.githubusercontent.com` 清单对比。 |
| **阶段 2：随包种子构建与启动释放闭环** | `plugins/seeds.json`<br>`scripts/build.ps1`<br>`internal/host` | 1. 验证首次启动自动释放种子、`SuperQuail` DLL 自动授信免弹窗运行。<br>2. 验证本地版本更高时不降级、宿主种子升级时平滑替换且保留用户开关状态、用户主动卸载后重启不再自动释放。 |
| **阶段 3：单行更新、一键全部更新与 UI 接入** | `internal/host`<br>`internal/gioui`<br>`internal/winui`<br>`docs/` | 1. 验证 `SuperQuail` DLL + 普通 Lua 批量一键更新 **0 弹窗**完成热替换并恢复运行。<br>2. 验证含第三方 DLL 变更或新增权限的批量更新**最多只弹 1 次汇总确认框**。<br>3. 通过 `CGO_ENABLED=0 go test ./...` 全量测试。 |
