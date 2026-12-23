// Package store is app-hub's SQLite persistence layer: devices, installed
// apps, per-app update monitoring configuration and runtime settings.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	ProxySettingKey        = "outbound_proxy"
	AISettingKey           = "ai_config"
	PollIntervalSettingKey = "poll_interval_sec"
)

const (
	CheckUnknown         = "unknown"
	CheckUpToDate        = "up_to_date"
	CheckUpdateAvailable = "update_available"
	CheckError           = "error"
)

type Store struct {
	db  *sql.DB
	now func() time.Time
}

type Device struct {
	ID              int64
	Name            string
	Address         string
	Connected       bool
	LastConnectedAt time.Time
	LastSeenAt      time.Time
	LastError       string
	InfoJSON        string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type App struct {
	ID                  int64
	DeviceID            int64
	Package             string
	VersionName         string
	VersionCode         string
	IsSystem            bool
	Installed           bool
	MonitorEnabled      bool
	Repo                string
	UseAI               bool
	AutoInstall         bool
	AssetFilter         string
	InstalledReleaseTag string
	LatestTag           string
	LatestReleaseAt     string
	LatestAsset         string
	LatestAssetURL      string
	SelectionReason     string
	CheckStatus         string
	LastCheckedAt       time.Time
	LastInstallAt       time.Time
	LastError           string
	InstallState        string
	InstallMessage      string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// AppSnapshot is one installed package read from a device.
type AppSnapshot struct {
	Package     string
	VersionName string
	VersionCode string
	IsSystem    bool
}

type CheckUpdate struct {
	LatestTag       string
	LatestReleaseAt string
	LatestAsset     string
	LatestAssetURL  string
	SelectionReason string
	Status          string
	LastError       string
	CheckedAt       time.Time
}

const appColumns = `id, device_id, package, version_name, version_code, is_system, installed,
	monitor_enabled, repo, use_ai, auto_install, asset_filter, installed_release_tag,
	latest_tag, latest_release_at, latest_asset, latest_asset_url, selection_reason, check_status,
	last_checked_at, last_install_at, last_error, install_state, install_message, created_at, updated_at`

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	address TEXT NOT NULL UNIQUE,
	connected INTEGER NOT NULL DEFAULT 0,
	last_connected_at TEXT NOT NULL DEFAULT '',
	last_seen_at TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	info_json TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS apps (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	package TEXT NOT NULL,
	version_name TEXT NOT NULL DEFAULT '',
	version_code TEXT NOT NULL DEFAULT '',
	is_system INTEGER NOT NULL DEFAULT 0,
	installed INTEGER NOT NULL DEFAULT 1,
	monitor_enabled INTEGER NOT NULL DEFAULT 0,
	repo TEXT NOT NULL DEFAULT '',
	use_ai INTEGER NOT NULL DEFAULT 0,
	auto_install INTEGER NOT NULL DEFAULT 0,
	asset_filter TEXT NOT NULL DEFAULT '',
	installed_release_tag TEXT NOT NULL DEFAULT '',
	latest_tag TEXT NOT NULL DEFAULT '',
	latest_release_at TEXT NOT NULL DEFAULT '',
	latest_asset TEXT NOT NULL DEFAULT '',
	latest_asset_url TEXT NOT NULL DEFAULT '',
	selection_reason TEXT NOT NULL DEFAULT '',
	check_status TEXT NOT NULL DEFAULT 'unknown',
	last_checked_at TEXT NOT NULL DEFAULT '',
	last_install_at TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	install_state TEXT NOT NULL DEFAULT '',
	install_message TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(device_id, package)
);
CREATE INDEX IF NOT EXISTS idx_apps_device ON apps(device_id);
CREATE INDEX IF NOT EXISTS idx_apps_monitor ON apps(monitor_enabled);
`
	_, err := s.db.Exec(schema)
	return err
}

func nowStr(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func parseTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ---------- settings ----------

func (s *Store) Setting(key string) (string, bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ---------- devices ----------

func (s *Store) ListDevices() ([]Device, error) {
	rows, err := s.db.Query(`SELECT id, name, address, connected, last_connected_at, last_seen_at,
		last_error, info_json, created_at, updated_at FROM devices ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanDevice(sc interface{ Scan(...any) error }) (Device, error) {
	var d Device
	var connected int
	var lastConnected, lastSeen, created, updated string
	err := sc.Scan(&d.ID, &d.Name, &d.Address, &connected, &lastConnected, &lastSeen,
		&d.LastError, &d.InfoJSON, &created, &updated)
	d.Connected = connected != 0
	d.LastConnectedAt = parseTime(lastConnected)
	d.LastSeenAt = parseTime(lastSeen)
	d.CreatedAt = parseTime(created)
	d.UpdatedAt = parseTime(updated)
	return d, err
}

func (s *Store) GetDevice(id int64) (Device, error) {
	row := s.db.QueryRow(`SELECT id, name, address, connected, last_connected_at, last_seen_at,
		last_error, info_json, created_at, updated_at FROM devices WHERE id = ?`, id)
	d, err := scanDevice(row)
	if errors.Is(err, sql.ErrNoRows) {
		return d, fmt.Errorf("设备不存在")
	}
	return d, err
}

// EnsureDevice returns the device for address, creating it or renaming it.
func (s *Store) EnsureDevice(name, address string) (Device, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = address
	}
	now := nowStr(s.now())
	var id int64
	err := s.db.QueryRow(`SELECT id FROM devices WHERE address = ?`, address).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		res, err := s.db.Exec(`INSERT INTO devices (name, address, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			name, address, now, now)
		if err != nil {
			return Device{}, err
		}
		id, _ = res.LastInsertId()
	case err != nil:
		return Device{}, err
	default:
		if _, err := s.db.Exec(`UPDATE devices SET name = ?, updated_at = ? WHERE id = ?`, name, now, id); err != nil {
			return Device{}, err
		}
	}
	return s.GetDevice(id)
}

func (s *Store) DeleteDevice(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM apps WHERE device_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM devices WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetDeviceConnection(id int64, connected bool, errMsg string, when time.Time) error {
	v := 0
	if connected {
		v = 1
	}
	now := s.now()
	_, err := s.db.Exec(`UPDATE devices SET connected = ?, last_error = ?,
		last_connected_at = CASE WHEN ? = 1 THEN ? ELSE last_connected_at END,
		last_seen_at = CASE WHEN ? = 1 THEN ? ELSE last_seen_at END,
		updated_at = ? WHERE id = ?`,
		v, errMsg, v, nowStr(when), v, nowStr(when), nowStr(now), id)
	return err
}

func (s *Store) SaveDeviceInfo(id int64, infoJSON string) error {
	_, err := s.db.Exec(`UPDATE devices SET info_json = ?, updated_at = ? WHERE id = ?`,
		infoJSON, nowStr(s.now()), id)
	return err
}

// SyncDeviceApps replaces the installed-app snapshot for one device while
// keeping each app's monitoring configuration.
func (s *Store) SyncDeviceApps(deviceID int64, apps []AppSnapshot) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowStr(s.now())
	if _, err := tx.Exec(`UPDATE apps SET installed = 0 WHERE device_id = ?`, deviceID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO apps (device_id, package, version_name, version_code, is_system,
		installed, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, ?, ?)
		ON CONFLICT(device_id, package) DO UPDATE SET
			version_name = excluded.version_name,
			version_code = excluded.version_code,
			is_system = excluded.is_system,
			installed = 1,
			updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, a := range apps {
		pkg := strings.TrimSpace(a.Package)
		if pkg == "" {
			continue
		}
		isSystem := 0
		if a.IsSystem {
			isSystem = 1
		}
		if _, err := stmt.Exec(deviceID, pkg, a.VersionName, a.VersionCode, isSystem, now, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- apps ----------

func scanApp(sc interface{ Scan(...any) error }) (App, error) {
	var a App
	var isSystem, installed, monitorEnabled, useAI, autoInstall int
	var lastChecked, lastInstall, created, updated string
	err := sc.Scan(&a.ID, &a.DeviceID, &a.Package, &a.VersionName, &a.VersionCode,
		&isSystem, &installed, &monitorEnabled, &a.Repo, &useAI, &autoInstall, &a.AssetFilter,
		&a.InstalledReleaseTag, &a.LatestTag, &a.LatestReleaseAt, &a.LatestAsset, &a.LatestAssetURL,
		&a.SelectionReason, &a.CheckStatus, &lastChecked, &lastInstall, &a.LastError,
		&a.InstallState, &a.InstallMessage, &created, &updated)
	a.IsSystem = isSystem != 0
	a.Installed = installed != 0
	a.MonitorEnabled = monitorEnabled != 0
	a.UseAI = useAI != 0
	a.AutoInstall = autoInstall != 0
	a.LastCheckedAt = parseTime(lastChecked)
	a.LastInstallAt = parseTime(lastInstall)
	a.CreatedAt = parseTime(created)
	a.UpdatedAt = parseTime(updated)
	return a, err
}

func (s *Store) ListApps(deviceID int64) ([]App, error) {
	rows, err := s.db.Query(`SELECT `+appColumns+` FROM apps WHERE device_id = ? ORDER BY package`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ListMonitoredApps() ([]App, error) {
	rows, err := s.db.Query(`SELECT ` + appColumns + ` FROM apps
		WHERE monitor_enabled = 1 AND repo <> '' ORDER BY device_id, package`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetApp(id int64) (App, error) {
	row := s.db.QueryRow(`SELECT `+appColumns+` FROM apps WHERE id = ?`, id)
	a, err := scanApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return a, fmt.Errorf("应用不存在")
	}
	return a, err
}

func (s *Store) GetAppByPackage(deviceID int64, pkg string) (App, error) {
	row := s.db.QueryRow(`SELECT `+appColumns+` FROM apps WHERE device_id = ? AND package = ?`, deviceID, pkg)
	a, err := scanApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return a, fmt.Errorf("应用不存在: %s", pkg)
	}
	return a, err
}

func (s *Store) UpdateAppConfig(id int64, monitorEnabled bool, repo string, useAI, autoInstall bool, assetFilter string) (App, error) {
	current, err := s.GetApp(id)
	if err != nil {
		return App{}, err
	}
	repo = strings.TrimSpace(repo)
	repoChanged := current.Repo != repo
	m := 0
	if monitorEnabled {
		m = 1
	}
	u := 0
	if useAI {
		u = 1
	}
	a := 0
	if autoInstall {
		a = 1
	}
	_, err = s.db.Exec(`UPDATE apps SET monitor_enabled = ?, repo = ?, use_ai = ?, auto_install = ?,
		asset_filter = ?, updated_at = ? WHERE id = ?`,
		m, repo, u, a, strings.TrimSpace(assetFilter), nowStr(s.now()), id)
	if err != nil {
		return App{}, err
	}
	if repoChanged {
		// Release info belongs to the old repository; drop it so the next check
		// starts clean.
		_, err = s.db.Exec(`UPDATE apps SET installed_release_tag = '', latest_tag = '',
			latest_release_at = '', latest_asset = '', latest_asset_url = '', selection_reason = '',
			check_status = 'unknown', last_checked_at = '', last_error = '', install_state = '',
			install_message = '', updated_at = ? WHERE id = ?`, nowStr(s.now()), id)
		if err != nil {
			return App{}, err
		}
	}
	return s.GetApp(id)
}

func (s *Store) UpdateAppCheck(id int64, u CheckUpdate) error {
	_, err := s.db.Exec(`UPDATE apps SET latest_tag = ?, latest_release_at = ?, latest_asset = ?,
		latest_asset_url = ?, selection_reason = ?, check_status = ?, last_error = ?,
		last_checked_at = ?, updated_at = ? WHERE id = ?`,
		u.LatestTag, u.LatestReleaseAt, u.LatestAsset, u.LatestAssetURL, u.SelectionReason,
		u.Status, u.LastError, nowStr(u.CheckedAt), nowStr(s.now()), id)
	return err
}

func (s *Store) SetAppInstallState(id int64, state, message, errMsg string) error {
	_, err := s.db.Exec(`UPDATE apps SET install_state = ?, install_message = ?, last_error = ?,
		updated_at = ? WHERE id = ?`, state, message, errMsg, nowStr(s.now()), id)
	return err
}

// MarkAppInstalled records a successful installation and the new installed version.
func (s *Store) MarkAppInstalled(id int64, releaseTag, versionName, versionCode string, when time.Time) error {
	_, err := s.db.Exec(`UPDATE apps SET installed_release_tag = ?, version_name = ?, version_code = ?,
		installed = 1, check_status = ?, last_install_at = ?, install_state = 'done',
		install_message = ?, last_error = '', updated_at = ? WHERE id = ?`,
		releaseTag, versionName, versionCode, CheckUpToDate, nowStr(when), "已安装 "+releaseTag,
		nowStr(s.now()), id)
	return err
}

// Counts returns device and monitored-app counters for /healthz.
func (s *Store) Counts() (devices, monitored int, err error) {
	err = s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM devices),
		(SELECT COUNT(*) FROM apps WHERE monitor_enabled = 1 AND repo <> '')`).Scan(&devices, &monitored)
	return
}
