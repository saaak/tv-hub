// Package monitor periodically checks monitored apps for new GitHub releases,
// selects the APK that fits each device and installs it over ADB.
package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"apphub/internal/adb"
	"apphub/internal/ai"
	"apphub/internal/apkicon"
	"apphub/internal/apkmeta"
	"apphub/internal/config"
	"apphub/internal/device"
	"apphub/internal/github"
	"apphub/internal/selector"
	"apphub/internal/store"
)

var ErrBusy = errors.New("该应用已有任务在进行中，请稍候")

type Engine struct {
	cfg    *config.Config
	st     *store.Store
	adb    *adb.Client
	gh     *github.Client
	ai     *ai.Client
	logger *slog.Logger

	mu   sync.Mutex
	busy map[int64]string

	devMu    sync.Mutex
	devLocks map[int64]*sync.Mutex

	iconMu      sync.Mutex
	iconSyncing map[int64]bool
}

func New(cfg *config.Config, st *store.Store, adbClient *adb.Client, gh *github.Client,
	aiClient *ai.Client, logger *slog.Logger) *Engine {
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		cfg: cfg, st: st, adb: adbClient, gh: gh, ai: aiClient, logger: logger,
		busy: map[int64]string{}, devLocks: map[int64]*sync.Mutex{},
		iconSyncing: map[int64]bool{},
	}
}

// deviceLock serializes ADB operations per device. app-hub holds a device's
// network ADB connection only for the duration of one operation, so another
// app on the LAN is not locked out while we are idle.
func (e *Engine) deviceLock(deviceID int64) *sync.Mutex {
	e.devMu.Lock()
	defer e.devMu.Unlock()
	m := e.devLocks[deviceID]
	if m == nil {
		m = &sync.Mutex{}
		e.devLocks[deviceID] = m
	}
	return m
}

// releaseADB drops the network ADB connection after an operation finishes.
func (e *Engine) releaseADB(address string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.adb.Disconnect(ctx, address); err != nil {
		e.logger.Warn("adb disconnect after operation failed", "address", address, "error", err)
	}
}

func (e *Engine) tryBegin(appID int64, stage string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.busy[appID]; ok {
		return false
	}
	e.busy[appID] = stage
	return true
}

func (e *Engine) setStage(appID int64, stage string) {
	e.mu.Lock()
	e.busy[appID] = stage
	e.mu.Unlock()
}

func (e *Engine) endBusy(appID int64) {
	e.mu.Lock()
	delete(e.busy, appID)
	e.mu.Unlock()
}

// Jobs returns a snapshot of running app jobs: app id -> current stage.
func (e *Engine) Jobs() map[int64]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[int64]string, len(e.busy))
	for k, v := range e.busy {
		out[k] = v
	}
	return out
}

// PollInterval is the effective polling interval (seconds).
func (e *Engine) PollInterval() int {
	if v, ok, err := e.st.Setting(store.PollIntervalSettingKey); err == nil && ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 30 {
			return n
		}
	}
	return e.cfg.Poll.IntervalSec
}

// AIConfig returns the runtime AI config (settings page overrides config.yaml).
func (e *Engine) AIConfig() ai.Config {
	out := ai.Config{
		Enabled: e.cfg.AI.Enabled, BaseURL: e.cfg.AI.BaseURL, APIKey: e.cfg.AI.APIKey,
		Model: e.cfg.AI.Model, TimeoutSec: e.cfg.AI.TimeoutSec,
	}
	if raw, ok, err := e.st.Setting(store.AISettingKey); err == nil && ok && strings.TrimSpace(raw) != "" {
		var stored ai.Config
		if err := json.Unmarshal([]byte(raw), &stored); err == nil {
			if stored.TimeoutSec < 5 {
				stored.TimeoutSec = e.cfg.AI.TimeoutSec
			}
			out = stored
		}
	}
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	out.APIKey = strings.TrimSpace(out.APIKey)
	out.Model = strings.TrimSpace(out.Model)
	if out.TimeoutSec < 5 {
		out.TimeoutSec = 30
	}
	return out
}

// TestAI checks the configured OpenAI-compatible endpoint.
func (e *Engine) TestAI(ctx context.Context, cfg ai.Config) error {
	return e.ai.Test(ctx, cfg)
}

// RefreshDevice connects over ADB and re-reads info and the app list.
func (e *Engine) RefreshDevice(ctx context.Context, deviceID int64) (store.Device, error) {
	d, err := e.st.GetDevice(deviceID)
	if err != nil {
		return d, err
	}
	lock := e.deviceLock(deviceID)
	lock.Lock()
	defer lock.Unlock()
	// Reading is a one-shot ADB session: release the connection even if a step
	// below fails, so other ADB clients on the LAN can connect again.
	defer e.releaseADB(d.Address)
	now := time.Now()
	if err := e.adb.Connect(ctx, d.Address); err != nil {
		_ = e.st.SetDeviceConnection(d.ID, false, err.Error(), now)
		return e.reloadDevice(deviceID), err
	}
	info, err := device.FetchInfo(ctx, e.adb, d.Address)
	if err != nil {
		_ = e.st.SetDeviceConnection(d.ID, false, err.Error(), now)
		return e.reloadDevice(deviceID), err
	}
	infoJSON, _ := json.Marshal(info)
	_ = e.st.SaveDeviceInfo(d.ID, string(infoJSON))
	apps, err := device.FetchApps(ctx, e.adb, d.Address)
	if err != nil {
		_ = e.st.SetDeviceConnection(d.ID, true, "读取应用列表失败: "+err.Error(), now)
		return e.reloadDevice(deviceID), err
	}
	if err := e.st.SyncDeviceApps(d.ID, device.Snapshots(apps)); err != nil {
		_ = e.st.SetDeviceConnection(d.ID, true, "保存应用列表失败: "+err.Error(), now)
		return e.reloadDevice(deviceID), err
	}
	_ = e.st.SetDeviceConnection(d.ID, true, "", now)
	e.StartIconPrefetch(d.ID)
	return e.reloadDevice(deviceID), nil
}

func (e *Engine) reloadDevice(id int64) store.Device {
	d, _ := e.st.GetDevice(id)
	return d
}

// DisconnectDevice closes any network ADB connection held for the device.
// It does not change the "last sync succeeded" flag shown in the UI.
func (e *Engine) DisconnectDevice(ctx context.Context, deviceID int64) (store.Device, error) {
	d, err := e.st.GetDevice(deviceID)
	if err != nil {
		return d, err
	}
	lock := e.deviceLock(deviceID)
	lock.Lock()
	defer lock.Unlock()
	_ = e.adb.Disconnect(ctx, d.Address)
	return e.reloadDevice(deviceID), nil
}

func validPackageName(pkg string) bool {
	if pkg == "" {
		return false
	}
	for _, r := range pkg {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '_' {
			continue
		}
		return false
	}
	return true
}

// iconPaths returns the cached icon and negative-cache marker for an app.
func (e *Engine) iconPaths(app store.App) (cachePath, failPath string) {
	versionKey := app.VersionCode
	if versionKey == "" {
		versionKey = app.VersionName
	}
	if versionKey == "" {
		versionKey = "0"
	}
	dir := filepath.Join(filepath.Dir(e.cfg.Storage.Path), "icons", fmt.Sprintf("%d", app.DeviceID))
	cachePath = filepath.Join(dir, safeSegment(app.Package)+"-"+safeSegment(versionKey)+".png")
	failPath = strings.TrimSuffix(cachePath, ".png") + ".fail"
	return cachePath, failPath
}

// IconAvailable reports whether a cached launcher icon exists for the app's
// current installed version. It never touches ADB.
func (e *Engine) IconAvailable(app store.App) bool {
	p, _ := e.iconPaths(app)
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

func (e *Engine) iconFailed(app store.App) bool {
	_, p := e.iconPaths(app)
	_, err := os.Stat(p)
	return err == nil
}

// IconsSyncing reports whether the background icon prefetch for a device is
// currently running.
func (e *Engine) IconsSyncing(deviceID int64) bool {
	e.iconMu.Lock()
	defer e.iconMu.Unlock()
	return e.iconSyncing[deviceID]
}

// StartIconPrefetch starts one background pass that fills missing third-party
// app icons. Each icon is fetched with its own short ADB session, released
// immediately afterwards, so the device is not held while the whole batch
// runs. Failures are cached and not retried for the same app version.
func (e *Engine) StartIconPrefetch(deviceID int64) {
	e.iconMu.Lock()
	if e.iconSyncing[deviceID] {
		e.iconMu.Unlock()
		return
	}
	e.iconSyncing[deviceID] = true
	e.iconMu.Unlock()

	go func() {
		defer func() {
			e.iconMu.Lock()
			delete(e.iconSyncing, deviceID)
			e.iconMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		apps, err := e.st.ListApps(deviceID)
		if err != nil {
			return
		}
		for _, app := range apps {
			if ctx.Err() != nil {
				return
			}
			if !app.Installed || app.IsSystem {
				continue
			}
			if e.IconAvailable(app) || e.iconFailed(app) {
				continue
			}
			if _, err := e.GetAppIcon(ctx, app.ID); err != nil {
				e.logger.Info("icon prefetch failed", "package", app.Package,
					"version", app.VersionName, "error", err)
			}
		}
	}()
}

// GetAppIcon returns the launcher icon for an installed app. The first request
// pulls the app's APK over ADB, extracts the icon and caches it under
// <data>/icons/<device>/<package>-<version>.png. Later requests hit the cache.
// Extraction failures are cached as .fail so a broken icon is not pulled again
// for the same app version. The ADB connection is released after the pull.
func (e *Engine) GetAppIcon(ctx context.Context, appID int64) ([]byte, error) {
	app, err := e.st.GetApp(appID)
	if err != nil {
		return nil, err
	}
	dev, err := e.st.GetDevice(app.DeviceID)
	if err != nil {
		return nil, err
	}
	cachePath, failPath := e.iconPaths(app)
	cacheDir := filepath.Dir(cachePath)
	if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
		return data, nil
	}
	if e.iconFailed(app) {
		return nil, errors.New("该应用此版本的图标无法提取，已跳过")
	}
	if !validPackageName(app.Package) {
		return nil, fmt.Errorf("包名包含非法字符: %q", app.Package)
	}

	lock := e.deviceLock(dev.ID)
	lock.Lock()
	defer lock.Unlock()
	defer e.releaseADB(dev.Address)
	if err := e.adb.Connect(ctx, dev.Address); err != nil {
		return nil, err
	}
	out, err := e.adb.Shell(ctx, dev.Address, "pm path "+app.Package, 30*time.Second)
	if err != nil {
		return nil, err
	}
	remote := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "package:"))
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, "base.apk") {
			remote = line
			break
		}
		if remote == "" {
			remote = line
		}
	}
	if remote == "" {
		return nil, errors.New("设备上没有找到该应用的 APK 路径")
	}

	tmp, err := os.CreateTemp("", "apphub-icon-*.apk")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	if err := e.adb.Pull(ctx, dev.Address, remote, tmpPath); err != nil {
		return nil, err
	}
	png, err := apkicon.Extract(tmpPath)
	if err != nil {
		_ = os.MkdirAll(cacheDir, 0o755)
		_ = os.WriteFile(failPath, []byte(err.Error()), 0o644)
		return nil, err
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	tmpIcon := cachePath + ".tmp"
	if err := os.WriteFile(tmpIcon, png, 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpIcon, cachePath); err != nil {
		_ = os.Remove(tmpIcon)
		return nil, err
	}
	_ = os.Remove(failPath)
	return png, nil
}

// GitHubInstallResult describes one ad-hoc install from a GitHub link.
type GitHubInstallResult struct {
	OK           bool   `json:"ok"`
	DeviceID     int64  `json:"device_id"`
	DeviceName   string `json:"device_name"`
	Package      string `json:"package,omitempty"`
	Repo         string `json:"repo"`
	Tag          string `json:"tag"`
	Asset        string `json:"asset"`
	Reason       string `json:"reason"`
	Bytes        int64  `json:"bytes"`
	MonitorAdded bool   `json:"monitor_added"`
	MonitorError string `json:"monitor_error,omitempty"`
	Message      string `json:"message"`
}

// InstallAPKFile installs an already-downloaded APK, refreshes the device's
// app list while connected and releases the ADB connection when done.
func (e *Engine) InstallAPKFile(ctx context.Context, deviceID int64, apkPath string) error {
	if _, err := os.Stat(apkPath); err != nil {
		return fmt.Errorf("安装包不存在: %w", err)
	}
	dev, err := e.st.GetDevice(deviceID)
	if err != nil {
		return err
	}
	lock := e.deviceLock(deviceID)
	lock.Lock()
	defer lock.Unlock()
	defer e.releaseADB(dev.Address)

	now := time.Now()
	if err := e.adb.Connect(ctx, dev.Address); err != nil {
		_ = e.st.SetDeviceConnection(dev.ID, false, err.Error(), now)
		return err
	}
	if _, err := e.adb.Install(ctx, dev.Address, apkPath); err != nil {
		_ = e.st.SetDeviceConnection(dev.ID, true, "", now)
		return err
	}
	// Best-effort refresh so the new/updated package shows up in the app list.
	if apps, err := device.FetchApps(ctx, e.adb, dev.Address); err != nil {
		_ = e.st.SetDeviceConnection(dev.ID, true, "安装成功，但读取应用列表失败: "+err.Error(), now)
	} else if err := e.st.SyncDeviceApps(dev.ID, device.Snapshots(apps)); err != nil {
		_ = e.st.SetDeviceConnection(dev.ID, true, "安装成功，但保存应用列表失败: "+err.Error(), now)
	} else {
		_ = e.st.SetDeviceConnection(dev.ID, true, "", now)
	}
	e.StartIconPrefetch(dev.ID)
	return nil
}

// InstallFromGitHub resolves a repo / release / direct APK link, selects the
// asset suitable for the device and installs it over ADB. The ADB connection
// is released as soon as the install and app-list refresh finish.
func (e *Engine) InstallFromGitHub(ctx context.Context, deviceID int64, link, assetFilter string, useAI, autoUpdate bool) (GitHubInstallResult, error) {
	var res GitHubInstallResult
	dev, err := e.st.GetDevice(deviceID)
	if err != nil {
		return res, err
	}
	res.DeviceID = dev.ID
	res.DeviceName = dev.Name
	parsed, err := github.ParseReleaseLink(link)
	if err != nil {
		return res, err
	}
	res.Repo = parsed.Repo

	abis := device.ABIsFromInfoJSON(dev.InfoJSON)
	if len(abis) == 0 {
		if _, err := e.RefreshDevice(ctx, dev.ID); err != nil {
			return res, fmt.Errorf("读取设备 ABI 失败: %w", err)
		}
		dev, _ = e.st.GetDevice(dev.ID)
		abis = device.ABIsFromInfoJSON(dev.InfoJSON)
	}
	if len(abis) == 0 {
		return res, errors.New("设备 ABI 列表为空，请先连接设备并刷新")
	}
	var info device.Info
	_ = json.Unmarshal([]byte(dev.InfoJSON), &info)
	profile := selector.Profile{
		Model: info.Model, Android: info.AndroidVersion, SDK: info.SDKVersion, ABIs: abis,
	}

	tag := parsed.Tag
	var assets []selector.Asset
	if parsed.AssetURL != "" {
		if tag == "" {
			rel, err := e.gh.LatestRelease(ctx, parsed.Repo)
			if err != nil {
				return res, err
			}
			tag = rel.Tag
		}
		assets = []selector.Asset{{Name: parsed.AssetName, URL: parsed.AssetURL}}
	} else {
		if tag == "" {
			rel, err := e.gh.LatestRelease(ctx, parsed.Repo)
			if err != nil {
				return res, err
			}
			tag = rel.Tag
		}
		assets, err = e.gh.Assets(ctx, parsed.Repo, tag)
		if err != nil {
			return res, err
		}
	}
	res.Tag = tag
	if tag == "" {
		return res, errors.New("无法确定 Release 版本")
	}
	candidates := selector.FilterByKeyword(assets, assetFilter)
	if len(candidates) == 0 {
		return res, fmt.Errorf("Release %s 中没有匹配资产关键词 %q 的文件", tag, assetFilter)
	}
	chosen, reason, err := e.chooseAsset(ctx, "", "", parsed.Repo, tag, profile, candidates, useAI)
	if err != nil {
		return res, err
	}
	res.Asset = chosen.Name
	res.Reason = reason

	dest := filepath.Join(e.cfg.Storage.DownloadsDir, "github-install", fmt.Sprintf("%d", dev.ID),
		safeSegment(parsed.Repo), safeSegment(tag), safeSegment(chosen.Name))
	n, err := e.gh.Download(ctx, chosen.URL, dest)
	if err != nil {
		return res, err
	}
	res.Bytes = n
	pkg, pkgErr := apkmeta.PackageName(dest)
	if pkgErr == nil {
		res.Package = pkg
	}
	if err := e.InstallAPKFile(ctx, dev.ID, dest); err != nil {
		return res, err
	}
	_ = os.Remove(dest)
	res.OK = true
	res.Message = fmt.Sprintf("已安装 %s（%s）", chosen.Name, tag)
	if autoUpdate {
		switch {
		case pkgErr != nil:
			res.MonitorError = "解析 APK 包名失败: " + pkgErr.Error()
		case !validPackageName(pkg):
			res.MonitorError = "APK 包名无效: " + pkg
		default:
			if err := e.registerAutoUpdate(dev.ID, pkg, parsed.Repo, assetFilter, useAI,
				tag, chosen, reason); err != nil {
				res.MonitorError = err.Error()
			} else {
				res.MonitorAdded = true
				res.Message += "，已加入自动更新"
			}
		}
		if res.MonitorError != "" {
			res.Message += "（加入自动更新失败：" + res.MonitorError + "）"
		}
	}
	return res, nil
}

// registerAutoUpdate adds the installed package to the monitored apps so the
// scheduler checks the repository and installs future releases automatically.
func (e *Engine) registerAutoUpdate(deviceID int64, pkg, repo, assetFilter string, useAI bool,
	tag string, chosen selector.Asset, reason string) error {
	app, err := e.st.GetAppByPackage(deviceID, pkg)
	if err != nil {
		return fmt.Errorf("应用列表中没有找到 %s，请刷新应用列表后手动配置", pkg)
	}
	if _, err := e.st.UpdateAppConfig(app.ID, true, repo, useAI, true, assetFilter); err != nil {
		return err
	}
	now := time.Now()
	if err := e.st.UpdateAppCheck(app.ID, store.CheckUpdate{
		LatestTag: tag, LatestAsset: chosen.Name, LatestAssetURL: chosen.URL,
		SelectionReason: reason, Status: store.CheckUpToDate, CheckedAt: now,
	}); err != nil {
		return err
	}
	if err := e.st.MarkAppInstalled(app.ID, tag, app.VersionName, app.VersionCode, now); err != nil {
		return err
	}
	e.StartIconPrefetch(deviceID)
	return nil
}

func (e *Engine) recordCheckError(app store.App, latestTag string, err error) {
	_ = e.st.UpdateAppCheck(app.ID, store.CheckUpdate{
		LatestTag: latestTag, Status: store.CheckError,
		LastError: err.Error(), CheckedAt: time.Now(),
	})
}

// CheckApp checks one monitored app for a new release. It returns ErrBusy
// when another job for the same app is running.
func (e *Engine) CheckApp(ctx context.Context, appID int64) (store.App, error) {
	if !e.tryBegin(appID, "检查 Release") {
		return store.App{}, ErrBusy
	}
	defer e.endBusy(appID)
	return e.checkApp(ctx, appID)
}

func (e *Engine) checkApp(ctx context.Context, appID int64) (store.App, error) {
	app, err := e.st.GetApp(appID)
	if err != nil {
		return app, err
	}
	if !app.MonitorEnabled || strings.TrimSpace(app.Repo) == "" {
		return app, errors.New("该应用尚未开启监控或未填写 GitHub 仓库")
	}
	dev, err := e.st.GetDevice(app.DeviceID)
	if err != nil {
		return app, err
	}
	repo, err := github.NormalizeRepo(app.Repo)
	if err != nil {
		e.recordCheckError(app, "", err)
		return e.reloadApp(appID), err
	}
	abis := device.ABIsFromInfoJSON(dev.InfoJSON)
	if len(abis) == 0 {
		if _, err := e.RefreshDevice(ctx, dev.ID); err != nil {
			e.recordCheckError(app, "", fmt.Errorf("读取设备 ABI 失败: %w", err))
			return e.reloadApp(appID), err
		}
		dev, _ = e.st.GetDevice(dev.ID)
		abis = device.ABIsFromInfoJSON(dev.InfoJSON)
	}
	if len(abis) == 0 {
		err := errors.New("设备 ABI 列表为空，请先连接设备并刷新")
		e.recordCheckError(app, "", err)
		return e.reloadApp(appID), err
	}

	latest, err := e.gh.LatestRelease(ctx, repo)
	if err != nil {
		e.recordCheckError(app, "", err)
		return e.reloadApp(appID), err
	}
	assets, err := e.gh.Assets(ctx, repo, latest.Tag)
	if err != nil {
		e.recordCheckError(app, latest.Tag, err)
		return e.reloadApp(appID), err
	}
	candidates := selector.FilterByKeyword(assets, app.AssetFilter)
	if len(candidates) == 0 {
		err := fmt.Errorf("Release %s 中没有匹配资产关键词 %q 的文件", latest.Tag, app.AssetFilter)
		e.recordCheckError(app, latest.Tag, err)
		return e.reloadApp(appID), err
	}

	var info device.Info
	_ = json.Unmarshal([]byte(dev.InfoJSON), &info)
	profile := selector.Profile{
		Model: info.Model, Android: info.AndroidVersion, SDK: info.SDKVersion, ABIs: abis,
	}

	chosen, reason, pickErr := e.chooseAsset(ctx, app.Package, app.VersionName, repo,
		latest.Tag, profile, candidates, app.UseAI)
	if pickErr != nil {
		e.recordCheckError(app, latest.Tag, pickErr)
		return e.reloadApp(appID), pickErr
	}

	status := store.CheckUpdateAvailable
	if ReleaseMatchesInstalled(latest.Tag, app.VersionName, app.InstalledReleaseTag) {
		status = store.CheckUpToDate
	}
	releaseAt := ""
	if !latest.PublishedAt.IsZero() {
		releaseAt = latest.PublishedAt.UTC().Format(time.RFC3339)
	}
	if err := e.st.UpdateAppCheck(app.ID, store.CheckUpdate{
		LatestTag: latest.Tag, LatestReleaseAt: releaseAt,
		LatestAsset: chosen.Name, LatestAssetURL: chosen.URL,
		SelectionReason: reason, Status: status, LastError: "", CheckedAt: time.Now(),
	}); err != nil {
		return e.reloadApp(appID), err
	}
	return e.reloadApp(appID), nil
}

// chooseAsset applies the optional AI selector and otherwise falls back to
// the ABI keyword rules. The returned reason is shown in the UI.
func (e *Engine) chooseAsset(ctx context.Context, pkg, version, repo, tag string,
	profile selector.Profile, assets []selector.Asset, useAI bool) (selector.Asset, string, error) {
	var chosen selector.Asset
	var reason string
	aiCfg := e.AIConfig()
	if useAI && aiCfg.Enabled {
		sel, aiErr := e.ai.ChooseAsset(ctx, aiCfg, ai.ChooseRequest{
			Package: pkg, VersionName: version, Repo: repo, Tag: tag,
			Profile: profile, Assets: assets,
		})
		if aiErr == nil {
			for _, a := range assets {
				if a.Name == sel.Asset && selector.IsAPK(a.Name) {
					chosen = a
					reason = "AI: " + sel.Reason
					break
				}
			}
		}
		if chosen.Name == "" {
			if aiErr == nil {
				aiErr = errors.New("AI 选择的资产不是可安装的 APK")
			}
			e.logger.Warn("ai asset selection failed, falling back to rules",
				"package", pkg, "tag", tag, "error", aiErr)
			reason = "（AI 判断失败，已回退规则：" + aiErr.Error() + "）"
		}
	}
	if chosen.Name == "" {
		res, err := selector.Pick(assets, profile.ABIs)
		if err != nil {
			return selector.Asset{}, "", err
		}
		chosen = res.Asset
		reason = res.Reason + reason
	}
	return chosen, reason, nil
}

func (e *Engine) reloadApp(id int64) store.App {
	a, _ := e.st.GetApp(id)
	return a
}

// StartCheck starts an asynchronous check job. It reports false when the app
// already has a job running.
func (e *Engine) StartCheck(appID int64) bool {
	if !e.tryBegin(appID, "检查 Release") {
		return false
	}
	go func() {
		defer e.endBusy(appID)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if _, err := e.checkApp(ctx, appID); err != nil {
			e.logger.Warn("check app failed", "app_id", appID, "error", err)
		}
	}()
	return true
}

// StartInstall starts an asynchronous download + ADB install job.
func (e *Engine) StartInstall(appID int64) (bool, error) {
	app, err := e.st.GetApp(appID)
	if err != nil {
		return false, err
	}
	if app.LatestTag == "" || app.LatestAsset == "" || app.LatestAssetURL == "" {
		return false, errors.New("还没有可安装的更新，请先检查更新")
	}
	if !e.tryBegin(appID, "下载 APK") {
		return false, ErrBusy
	}
	go e.install(appID)
	return true, nil
}

func safeSegment(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	s = strings.ReplaceAll(s, "..", "_")
	if s == "" {
		return "unknown"
	}
	return s
}

func (e *Engine) failInstall(app store.App, msg string, err error) {
	errMsg := msg
	if err != nil {
		errMsg = msg + ": " + err.Error()
	}
	_ = e.st.SetAppInstallState(app.ID, "failed", msg, errMsg)
	e.logger.Warn("install failed", "app", app.Package, "tag", app.LatestTag, "error", err)
}

func (e *Engine) install(appID int64) {
	defer e.endBusy(appID)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()

	app, err := e.st.GetApp(appID)
	if err != nil {
		return
	}
	dev, err := e.st.GetDevice(app.DeviceID)
	if err != nil {
		e.failInstall(app, "读取设备失败", err)
		return
	}
	if app.LatestAssetURL == "" || app.LatestAsset == "" || app.LatestTag == "" {
		e.failInstall(app, "没有可安装的资产，请先检查更新", nil)
		return
	}
	_ = e.st.SetAppInstallState(app.ID, "downloading", "正在下载 "+app.LatestAsset, "")
	dest := filepath.Join(e.cfg.Storage.DownloadsDir, fmt.Sprintf("%d", dev.ID),
		safeSegment(app.Package), safeSegment(app.LatestTag), safeSegment(app.LatestAsset))
	n, err := e.gh.Download(ctx, app.LatestAssetURL, dest)
	if err != nil {
		e.failInstall(app, "下载 APK 失败", err)
		return
	}
	e.logger.Info("apk downloaded", "app", app.Package, "asset", app.LatestAsset, "bytes", n)

	e.setStage(appID, "等待设备 ADB")
	_ = e.st.SetAppInstallState(app.ID, "installing", "等待设备 ADB 空闲…", "")
	lock := e.deviceLock(dev.ID)
	lock.Lock()
	defer lock.Unlock()
	// The device connection is only needed for this install; drop it as soon
	// as the operation (successful or not) finishes.
	defer e.releaseADB(dev.Address)

	e.setStage(appID, "安装 APK")
	_ = e.st.SetAppInstallState(app.ID, "installing", "正在通过 ADB 安装 "+app.LatestAsset, "")
	now := time.Now()
	if err := e.adb.Connect(ctx, dev.Address); err != nil {
		_ = e.st.SetDeviceConnection(dev.ID, false, err.Error(), now)
		e.failInstall(app, "ADB 连接设备失败", err)
		return
	}
	if _, err := e.adb.Install(ctx, dev.Address, dest); err != nil {
		_ = e.st.SetDeviceConnection(dev.ID, true, "", now)
		e.failInstall(app, "ADB 安装失败", err)
		return
	}
	versionName, versionCode := app.VersionName, app.VersionCode
	refreshFailed := false
	if installed, found, err := device.FetchApp(ctx, e.adb, dev.Address, app.Package); err != nil {
		refreshFailed = true
		e.logger.Warn("refresh installed app version failed", "app", app.Package, "error", err)
	} else if found {
		versionName, versionCode = installed.VersionName, installed.VersionCode
	}
	if err := e.st.MarkAppInstalled(app.ID, app.LatestTag, versionName, versionCode, time.Now()); err != nil {
		e.failInstall(app, "安装成功但保存状态失败", err)
		return
	}
	message := "已安装 " + app.LatestTag
	if versionName != "" {
		message += "（版本 " + versionName + "）"
	}
	if refreshFailed {
		message += "，版本号未能刷新，可重新连接设备查看"
	}
	_ = e.st.SetAppInstallState(app.ID, "done", message, "")
	_ = e.st.SetDeviceConnection(dev.ID, true, "", time.Now())
	e.StartIconPrefetch(dev.ID)
	if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
		e.logger.Warn("remove downloaded apk failed", "path", dest, "error", err)
	}
}

// Run starts the periodic checker and blocks until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(8 * time.Second):
	}
	e.runRound(ctx)
	last := time.Now()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if time.Since(last) < time.Duration(e.PollInterval())*time.Second {
				continue
			}
			last = time.Now()
			e.runRound(ctx)
		}
	}
}

func (e *Engine) runRound(ctx context.Context) {
	apps, err := e.st.ListMonitoredApps()
	if err != nil {
		e.logger.Error("list monitored apps failed", "error", err)
		return
	}
	if len(apps) == 0 {
		return
	}
	e.logger.Info("release check round started", "apps", len(apps))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for _, a := range apps {
		if ctx.Err() != nil {
			break
		}
		a := a
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			updated, err := e.CheckApp(ctx, a.ID)
			if err != nil {
				e.logger.Warn("scheduled check failed", "app", a.Package, "repo", a.Repo, "error", err)
				return
			}
			if updated.AutoInstall && updated.CheckStatus == store.CheckUpdateAvailable && updated.LatestAssetURL != "" {
				if _, err := e.StartInstall(updated.ID); err != nil {
					e.logger.Warn("auto install not started", "app", updated.Package, "error", err)
				}
			}
		}()
	}
	wg.Wait()
	e.logger.Info("release check round finished", "apps", len(apps))
}
