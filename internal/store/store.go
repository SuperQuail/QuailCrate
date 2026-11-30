package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type Preference struct {
	Exists  bool
	Enabled bool
	Grants  []string
}

type NativeTrust struct {
	Exists    bool
	SHA256    string
	TrustedAt int64
}

type InstalledPlugin struct {
	ID               string
	SourceURL        string
	RepoOwner        string
	RepoName         string
	RefOrTag         string
	AssetName        string
	InstalledVersion string
	InstalledAt      int64
	Official         bool
	CheckETag        string
	AvailableVersion string
	AvailableRef     string
	AvailableAsset   string
	CheckedAt        int64
}

type SeededPlugin struct {
	ID                string
	LastSeededVersion string
	Uninstalled       bool
	UpdatedAt         int64
}

type InstallCommitOptions struct {
	Fresh       bool
	TrustDigest string
	TrustedAt   int64
	SetPref     bool
	Enabled     bool
	Grants      []string
	SeedVersion string
}

type PluginUpdateCheck struct {
	ID                       string
	ExpectedInstalledVersion string
	ExpectedSourceURL        string
	Official                 bool
	CheckETag                string
	AvailableVersion         string
	AvailableRef             string
	AvailableAsset           string
	CheckedAt                int64
}

type Widget struct {
	ID, Type, Monitor              string
	X, Y, Width, Height            int
	Placed                         bool
	Collapsed, Locked, AlwaysOnTop bool
	ExpandedHeight                 int
	IconSize                       int
}

type Snapshot struct {
	Initialized bool
	State       json.RawMessage
	Widgets     []Widget
}

type Mutations struct {
	Initialize bool
	State      json.RawMessage
	Create     []Widget
	Delete     []string
}

func Open(dir string) (*Store, error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, "state.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.initialize(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) initialize() error {
	const schema = `
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS plugin_preferences (
	id TEXT PRIMARY KEY, enabled INTEGER NOT NULL, grants TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS plugin_state (
	id TEXT PRIMARY KEY, state TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS widgets (
	plugin TEXT NOT NULL, id TEXT NOT NULL, type TEXT NOT NULL,
	monitor TEXT NOT NULL DEFAULT '', x INTEGER NOT NULL DEFAULT 0,
	y INTEGER NOT NULL DEFAULT 0, width INTEGER NOT NULL DEFAULT 0,
	height INTEGER NOT NULL DEFAULT 0, placed INTEGER NOT NULL DEFAULT 0,
	collapsed INTEGER NOT NULL DEFAULT 0, locked INTEGER NOT NULL DEFAULT 0,
	always_on_top INTEGER NOT NULL DEFAULT 0, expanded_height INTEGER NOT NULL DEFAULT 0,
	icon_size INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (plugin, id)
);
CREATE TABLE IF NOT EXISTS native_plugin_trust (
	id TEXT PRIMARY KEY, sha256 TEXT NOT NULL, trusted_at INTEGER NOT NULL
);`
	const createInstalledV6 = `
CREATE TABLE IF NOT EXISTS installed_plugins (
	id TEXT PRIMARY KEY,
	source_url TEXT NOT NULL,
	repo_owner TEXT NOT NULL DEFAULT '',
	repo_name TEXT NOT NULL DEFAULT '',
	ref_or_tag TEXT NOT NULL DEFAULT '',
	asset_name TEXT NOT NULL DEFAULT '',
	installed_version TEXT NOT NULL,
	installed_at INTEGER NOT NULL
);`
	const migrateV6ToV7 = `
ALTER TABLE installed_plugins ADD COLUMN official INTEGER NOT NULL DEFAULT 0;
ALTER TABLE installed_plugins ADD COLUMN check_etag TEXT NOT NULL DEFAULT '';
ALTER TABLE installed_plugins ADD COLUMN available_version TEXT NOT NULL DEFAULT '';
ALTER TABLE installed_plugins ADD COLUMN available_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE installed_plugins ADD COLUMN available_asset TEXT NOT NULL DEFAULT '';
ALTER TABLE installed_plugins ADD COLUMN checked_at INTEGER NOT NULL DEFAULT 0;
UPDATE installed_plugins SET official = 1 WHERE lower(repo_owner) = 'superquail' AND asset_name != '';
CREATE TABLE IF NOT EXISTS seeded_plugins (
	id TEXT PRIMARY KEY,
	last_seeded_version TEXT NOT NULL,
	uninstalled INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
PRAGMA user_version = 7;`
	const createFreshV7 = `
CREATE TABLE IF NOT EXISTS installed_plugins (
	id TEXT PRIMARY KEY,
	source_url TEXT NOT NULL,
	repo_owner TEXT NOT NULL DEFAULT '',
	repo_name TEXT NOT NULL DEFAULT '',
	ref_or_tag TEXT NOT NULL DEFAULT '',
	asset_name TEXT NOT NULL DEFAULT '',
	installed_version TEXT NOT NULL,
	installed_at INTEGER NOT NULL,
	official INTEGER NOT NULL DEFAULT 0,
	check_etag TEXT NOT NULL DEFAULT '',
	available_version TEXT NOT NULL DEFAULT '',
	available_ref TEXT NOT NULL DEFAULT '',
	available_asset TEXT NOT NULL DEFAULT '',
	checked_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS seeded_plugins (
	id TEXT PRIMARY KEY,
	last_seeded_version TEXT NOT NULL,
	uninstalled INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
PRAGMA user_version = 7;`
	if _, err := s.db.Exec("PRAGMA busy_timeout = 3000"); err != nil {
		return err
	}
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 7 {
		return nil
	}
	if version >= 1 && version <= 6 {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if version == 1 {
			const migrateV1ToV2 = `
ALTER TABLE widgets ADD COLUMN collapsed INTEGER NOT NULL DEFAULT 0;
ALTER TABLE widgets ADD COLUMN locked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE widgets ADD COLUMN hover_expand INTEGER NOT NULL DEFAULT 0;
ALTER TABLE widgets ADD COLUMN expanded_height INTEGER NOT NULL DEFAULT 0;`
			if _, err := tx.Exec(migrateV1ToV2); err != nil {
				return err
			}
		}
		if version <= 2 {
			const migrateV2ToV3 = `
ALTER TABLE widgets ADD COLUMN icon_size INTEGER NOT NULL DEFAULT 0;`
			if _, err := tx.Exec(migrateV2ToV3); err != nil {
				return err
			}
		}
		if version <= 3 {
			const migrateV3ToV4 = `
CREATE TABLE IF NOT EXISTS native_plugin_trust (
	id TEXT PRIMARY KEY, sha256 TEXT NOT NULL, trusted_at INTEGER NOT NULL
);`
			if _, err := tx.Exec(migrateV3ToV4); err != nil {
				return err
			}
		}
		if version <= 4 {
			const migrateV4ToV5 = `
ALTER TABLE widgets DROP COLUMN hover_expand;
ALTER TABLE widgets ADD COLUMN always_on_top INTEGER NOT NULL DEFAULT 0;`
			if _, err := tx.Exec(migrateV4ToV5); err != nil {
				return err
			}
		}
		if version <= 5 {
			if _, err := tx.Exec(createInstalledV6); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(migrateV6ToV7); err != nil {
			return err
		}
		return tx.Commit()
	}
	if version != 0 {
		return fmt.Errorf("unsupported database version %d", version)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema + createFreshV7); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Setting(ctx context.Context, key, fallback string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return fallback, nil
	}
	return value, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// DirectoryGrantsSettingKey identifies the persisted user-picked directories for a plugin.
func DirectoryGrantsSettingKey(id string) string {
	return fmt.Sprintf("directories.%x", sha256.Sum256([]byte(id)))
}

func (s *Store) Preference(ctx context.Context, id string) (Preference, error) {
	var p Preference
	var grants string
	err := s.db.QueryRowContext(ctx, "SELECT enabled, grants FROM plugin_preferences WHERE id = ?", id).
		Scan(&p.Enabled, &grants)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.Exists = true
	return p, json.Unmarshal([]byte(grants), &p.Grants)
}

func (s *Store) SetPreference(ctx context.Context, id string, enabled bool, grants []string) error {
	encoded, err := json.Marshal(grants)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO plugin_preferences(id, enabled, grants) VALUES(?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET enabled = excluded.enabled, grants = excluded.grants`, id, enabled, string(encoded))
	return err
}

func (s *Store) NativeTrust(ctx context.Context, id string) (NativeTrust, error) {
	var trust NativeTrust
	err := s.db.QueryRowContext(ctx, "SELECT sha256, trusted_at FROM native_plugin_trust WHERE id = ?", id).
		Scan(&trust.SHA256, &trust.TrustedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return trust, nil
	}
	if err != nil {
		return trust, err
	}
	trust.Exists = true
	return trust, nil
}

func (s *Store) SetNativeTrust(ctx context.Context, id, digest string, trustedAt int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO native_plugin_trust(id, sha256, trusted_at) VALUES(?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET sha256 = excluded.sha256, trusted_at = excluded.trusted_at`, id, digest, trustedAt)
	return err
}

func (s *Store) DeleteNativeTrust(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM native_plugin_trust WHERE id = ?", id)
	return err
}

const installedPluginColumns = `id, source_url, repo_owner, repo_name, ref_or_tag, asset_name, installed_version, installed_at,
	official, check_etag, available_version, available_ref, available_asset, checked_at`

func (s *Store) InstalledPlugin(ctx context.Context, id string) (InstalledPlugin, error) {
	meta, err := scanInstalledPlugin(s.db.QueryRowContext(ctx,
		"SELECT "+installedPluginColumns+" FROM installed_plugins WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return InstalledPlugin{}, nil
	}
	return meta, err
}

func (s *Store) AllInstalledPlugins(ctx context.Context) (map[string]InstalledPlugin, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+installedPluginColumns+" FROM installed_plugins")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	installed := make(map[string]InstalledPlugin)
	for rows.Next() {
		meta, err := scanInstalledPlugin(rows)
		if err != nil {
			return nil, err
		}
		installed[meta.ID] = meta
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return installed, nil
}

func scanInstalledPlugin(row interface{ Scan(...any) error }) (InstalledPlugin, error) {
	var meta InstalledPlugin
	var official int
	err := row.Scan(&meta.ID, &meta.SourceURL, &meta.RepoOwner, &meta.RepoName, &meta.RefOrTag,
		&meta.AssetName, &meta.InstalledVersion, &meta.InstalledAt,
		&official, &meta.CheckETag, &meta.AvailableVersion, &meta.AvailableRef, &meta.AvailableAsset, &meta.CheckedAt)
	meta.Official = official != 0
	return meta, err
}

func (s *Store) SetInstalledPlugin(ctx context.Context, meta InstalledPlugin) error {
	return s.CommitInstalledPlugin(ctx, meta, InstallCommitOptions{})
}

// SetNewInstalledPlugin clears stale authorizations for a plugin whose package is absent.
func (s *Store) SetNewInstalledPlugin(ctx context.Context, meta InstalledPlugin) error {
	return s.CommitInstalledPlugin(ctx, meta, InstallCommitOptions{Fresh: true})
}

// CommitInstalledPlugin atomically persists installed package metadata together with
// optional trust, preference, and seed state updates.
func (s *Store) CommitInstalledPlugin(ctx context.Context, meta InstalledPlugin, opts InstallCommitOptions) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if opts.Fresh {
		if _, err := tx.ExecContext(ctx, "DELETE FROM native_plugin_trust WHERE id = ?", meta.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM plugin_preferences WHERE id = ?", meta.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", DirectoryGrantsSettingKey(meta.ID)); err != nil {
			return err
		}
	}
	official := 0
	if meta.Official {
		official = 1
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO installed_plugins (`+installedPluginColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET source_url = excluded.source_url, repo_owner = excluded.repo_owner,
			repo_name = excluded.repo_name, ref_or_tag = excluded.ref_or_tag, asset_name = excluded.asset_name,
			installed_version = excluded.installed_version, installed_at = excluded.installed_at,
			official = excluded.official, check_etag = excluded.check_etag,
			available_version = excluded.available_version, available_ref = excluded.available_ref,
			available_asset = excluded.available_asset, checked_at = excluded.checked_at`,
		meta.ID, meta.SourceURL, meta.RepoOwner, meta.RepoName, meta.RefOrTag,
		meta.AssetName, meta.InstalledVersion, meta.InstalledAt,
		official, meta.CheckETag, meta.AvailableVersion, meta.AvailableRef, meta.AvailableAsset, meta.CheckedAt); err != nil {
		return err
	}
	if opts.TrustDigest != "" {
		trustedAt := opts.TrustedAt
		if trustedAt == 0 {
			trustedAt = meta.InstalledAt
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO native_plugin_trust(id, sha256, trusted_at) VALUES(?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET sha256 = excluded.sha256, trusted_at = excluded.trusted_at`,
			meta.ID, opts.TrustDigest, trustedAt); err != nil {
			return err
		}
	}
	if opts.SetPref {
		encoded, err := json.Marshal(opts.Grants)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO plugin_preferences(id, enabled, grants) VALUES(?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET enabled = excluded.enabled, grants = excluded.grants`,
			meta.ID, opts.Enabled, string(encoded)); err != nil {
			return err
		}
	}
	updatedAt := meta.InstalledAt
	if updatedAt == 0 {
		updatedAt = time.Now().Unix()
	}
	if opts.SeedVersion != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO seeded_plugins(id, last_seeded_version, uninstalled, updated_at)
			VALUES(?, ?, 0, ?)
			ON CONFLICT(id) DO UPDATE SET last_seeded_version = excluded.last_seeded_version,
				uninstalled = 0, updated_at = excluded.updated_at`,
			meta.ID, opts.SeedVersion, updatedAt); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE seeded_plugins SET uninstalled = 0, updated_at = ? WHERE id = ? AND uninstalled != 0`,
			updatedAt, meta.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) UpdatePluginCheck(ctx context.Context, check PluginUpdateCheck) error {
	official := 0
	if check.Official {
		official = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE installed_plugins
		SET official = ?, check_etag = ?, available_version = ?, available_ref = ?, available_asset = ?, checked_at = ?
		WHERE id = ? AND installed_version = ? AND source_url = ?`,
		official, check.CheckETag, check.AvailableVersion, check.AvailableRef, check.AvailableAsset, check.CheckedAt,
		check.ID, check.ExpectedInstalledVersion, check.ExpectedSourceURL)
	return err
}

func (s *Store) SeededPlugin(ctx context.Context, id string) (SeededPlugin, error) {
	var item SeededPlugin
	var uninstalled int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, last_seeded_version, uninstalled, updated_at FROM seeded_plugins WHERE id = ?`, id).
		Scan(&item.ID, &item.LastSeededVersion, &uninstalled, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SeededPlugin{}, nil
	}
	item.Uninstalled = uninstalled != 0
	return item, err
}

func (s *Store) AllSeededPlugins(ctx context.Context) (map[string]SeededPlugin, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, last_seeded_version, uninstalled, updated_at FROM seeded_plugins`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]SeededPlugin)
	for rows.Next() {
		var item SeededPlugin
		var uninstalled int
		if err := rows.Scan(&item.ID, &item.LastSeededVersion, &uninstalled, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.Uninstalled = uninstalled != 0
		out[item.ID] = item
	}
	return out, rows.Err()
}

func (s *Store) PurgePlugin(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", DirectoryGrantsSettingKey(id)); err != nil {
		return err
	}
	for _, query := range []string{
		"DELETE FROM installed_plugins WHERE id = ?",
		"DELETE FROM native_plugin_trust WHERE id = ?",
		"DELETE FROM plugin_preferences WHERE id = ?",
		"DELETE FROM plugin_state WHERE id = ?",
		"DELETE FROM widgets WHERE plugin = ?",
	} {
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO seeded_plugins(id, last_seeded_version, uninstalled, updated_at)
		VALUES(?, '', 1, ?)
		ON CONFLICT(id) DO UPDATE SET uninstalled = 1, updated_at = excluded.updated_at`,
		id, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Snapshot(ctx context.Context, plugin string) (Snapshot, error) {
	out := Snapshot{State: json.RawMessage("{}")}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var state string
	err = tx.QueryRowContext(ctx, "SELECT state FROM plugin_state WHERE id = ?", plugin).Scan(&state)
	if err == nil {
		out.Initialized = true
		out.State = json.RawMessage(state)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, type, monitor, x, y, width, height, placed,
		collapsed, locked, always_on_top, expanded_height, icon_size
		FROM widgets WHERE plugin = ? ORDER BY rowid`, plugin)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var widget Widget
		if err := rows.Scan(&widget.ID, &widget.Type, &widget.Monitor, &widget.X, &widget.Y, &widget.Width, &widget.Height, &widget.Placed,
			&widget.Collapsed, &widget.Locked, &widget.AlwaysOnTop, &widget.ExpandedHeight, &widget.IconSize); err != nil {
			return out, err
		}
		out.Widgets = append(out.Widgets, widget)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func (s *Store) Apply(ctx context.Context, plugin string, change Mutations) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if change.Initialize {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO plugin_state(id, state) VALUES(?, '{}')`, plugin); err != nil {
			return err
		}
	}
	if len(change.State) != 0 {
		if !json.Valid(change.State) {
			return errors.New("invalid plugin state JSON")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO plugin_state(id, state) VALUES(?, ?)
			ON CONFLICT(id) DO UPDATE SET state = excluded.state`, plugin, string(change.State)); err != nil {
			return err
		}
	}
	for _, id := range change.Delete {
		if _, err := tx.ExecContext(ctx, "DELETE FROM widgets WHERE plugin = ? AND id = ?", plugin, id); err != nil {
			return err
		}
	}
	for _, item := range change.Create {
		if _, err := tx.ExecContext(ctx, `INSERT INTO widgets(plugin, id, type, width, height) VALUES(?, ?, ?, ?, ?)`,
			plugin, item.ID, item.Type, item.Width, item.Height); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Move(ctx context.Context, plugin string, w Widget) error {
	_, err := s.db.ExecContext(ctx, `UPDATE widgets SET monitor = ?, x = ?, y = ?, width = ?, height = ?, placed = ?,
		collapsed = ?, locked = ?, always_on_top = ?, expanded_height = ?, icon_size = ?
		WHERE plugin = ? AND id = ?`, w.Monitor, w.X, w.Y, w.Width, w.Height, w.Placed,
		w.Collapsed, w.Locked, w.AlwaysOnTop, w.ExpandedHeight, w.IconSize, plugin, w.ID)
	return err
}
