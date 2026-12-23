// Package web is app-hub's HTTP API and embedded single-page UI.
package web

import (
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"apphub/internal/adb"
	"apphub/internal/config"
	"apphub/internal/device"
	"apphub/internal/monitor"
	"apphub/internal/store"
	"apphub/internal/version"
)

//go:embed static
var staticEmbed embed.FS

type Server struct {
	cfg    *config.Config
	st     *store.Store
	engine *monitor.Engine
	adb    *adb.Client
	logger *slog.Logger
	static fs.FS
	mux    *http.ServeMux
}

func New(cfg *config.Config, st *store.Store, engine *monitor.Engine, adbClient *adb.Client, logger *slog.Logger) *Server {
	static, _ := fs.Sub(staticEmbed, "static")
	s := &Server{cfg: cfg, st: st, engine: engine, adb: adbClient, logger: logger, static: static, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.withPathPrefix(s.mux)
}

func (s *Server) gatewayPrefix() string {
	return strings.TrimRight(s.cfg.Server.GatewayPrefix, "/")
}

func (s *Server) withPathPrefix(next http.Handler) http.Handler {
	prefix := s.gatewayPrefix()
	if prefix == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep the standard health probe available at the root as well.
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == prefix {
			target := prefix + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		if strings.HasPrefix(r.URL.Path, prefix+"/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			r2.URL.RawPath = ""
			next.ServeHTTP(w, r2)
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			target := prefix + r.URL.Path
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		http.NotFound(w, r)
	})
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /healthz", s.handleHealth)
	m.HandleFunc("GET /{$}", s.handleIndex)
	m.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(s.static))))

	m.HandleFunc("GET /api/devices", s.listDevices)
	m.HandleFunc("POST /api/devices", s.createDevice)
	m.HandleFunc("POST /api/scan-lan", s.scanLAN)
	m.HandleFunc("DELETE /api/devices/{id}", s.deleteDevice)
	m.HandleFunc("POST /api/devices/{id}/refresh", s.refreshDevice)
	m.HandleFunc("POST /api/devices/{id}/disconnect", s.disconnectDevice)
	m.HandleFunc("POST /api/devices/{id}/install-upload", s.installUpload)
	m.HandleFunc("POST /api/devices/{id}/install-github", s.installFromGitHub)
	m.HandleFunc("GET /api/devices/{id}/apps", s.listDeviceApps)

	m.HandleFunc("GET /api/monitored", s.listMonitored)
	m.HandleFunc("PUT /api/apps/{id}", s.updateApp)
	m.HandleFunc("GET /api/apps/{id}/icon", s.appIcon)
	m.HandleFunc("POST /api/apps/{id}/check", s.checkApp)
	m.HandleFunc("POST /api/apps/{id}/install", s.installApp)
	m.HandleFunc("GET /api/jobs", s.listJobs)
	m.HandleFunc("POST /api/check-all", s.checkAll)

	m.HandleFunc("GET /api/settings", s.getSettings)
	m.HandleFunc("PUT /api/settings", s.putSettings)
	m.HandleFunc("POST /api/settings/test-ai", s.testAI)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.static, "index.html")
	if err != nil {
		http.Error(w, "index.html missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-src 'self'")
	_, _ = w.Write(data)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	devices, monitored, err := s.st.Counts()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"service":    "app-hub",
		"version":    version.Version,
		"build_time": version.BuildTime,
		"devices":    devices,
		"monitored":  monitored,
		"time":       time.Now().Format(time.RFC3339),
	})
}

// ---------- DTOs ----------

type deviceDTO struct {
	ID              int64        `json:"id"`
	Name            string       `json:"name"`
	Address         string       `json:"address"`
	Connected       bool         `json:"connected"`
	LastConnectedAt string       `json:"last_connected_at"`
	LastSeenAt      string       `json:"last_seen_at"`
	LastError       string       `json:"last_error"`
	Info            *device.Info `json:"info,omitempty"`
	IconsSyncing    bool         `json:"icons_syncing"`
	CreatedAt       string       `json:"created_at"`
}

func toDeviceDTO(d store.Device) deviceDTO {
	out := deviceDTO{
		ID: d.ID, Name: d.Name, Address: d.Address, Connected: d.Connected,
		LastConnectedAt: ts(d.LastConnectedAt), LastSeenAt: ts(d.LastSeenAt),
		LastError: d.LastError, CreatedAt: ts(d.CreatedAt),
	}
	if d.InfoJSON != "" {
		var info device.Info
		if err := json.Unmarshal([]byte(d.InfoJSON), &info); err == nil {
			out.Info = &info
		}
	}
	return out
}

func (s *Server) deviceDTO(d store.Device) deviceDTO {
	out := toDeviceDTO(d)
	out.IconsSyncing = s.engine.IconsSyncing(d.ID)
	return out
}

type appDTO struct {
	ID                  int64  `json:"id"`
	DeviceID            int64  `json:"device_id"`
	DeviceName          string `json:"device_name,omitempty"`
	DeviceAddress       string `json:"device_address,omitempty"`
	DeviceConnected     bool   `json:"device_connected"`
	IconAvailable       bool   `json:"icon_available"`
	Package             string `json:"package"`
	VersionName         string `json:"version_name"`
	VersionCode         string `json:"version_code"`
	IsSystem            bool   `json:"is_system"`
	Installed           bool   `json:"installed"`
	MonitorEnabled      bool   `json:"monitor_enabled"`
	Repo                string `json:"repo"`
	UseAI               bool   `json:"use_ai"`
	AutoInstall         bool   `json:"auto_install"`
	AssetFilter         string `json:"asset_filter"`
	InstalledReleaseTag string `json:"installed_release_tag"`
	LatestTag           string `json:"latest_tag"`
	LatestReleaseAt     string `json:"latest_release_at"`
	LatestAsset         string `json:"latest_asset"`
	LatestAssetURL      string `json:"latest_asset_url"`
	SelectionReason     string `json:"selection_reason"`
	CheckStatus         string `json:"check_status"`
	LastCheckedAt       string `json:"last_checked_at"`
	LastInstallAt       string `json:"last_install_at"`
	LastError           string `json:"last_error"`
	InstallState        string `json:"install_state"`
	InstallMessage      string `json:"install_message"`
	Busy                string `json:"busy,omitempty"`
	CreatedAt           string `json:"created_at"`
	UpdatedAt           string `json:"updated_at"`
}

func toAppDTO(a store.App, busy map[int64]string) appDTO {
	return appDTO{
		ID: a.ID, DeviceID: a.DeviceID, Package: a.Package, VersionName: a.VersionName,
		VersionCode: a.VersionCode, IsSystem: a.IsSystem, Installed: a.Installed,
		MonitorEnabled: a.MonitorEnabled, Repo: a.Repo, UseAI: a.UseAI, AutoInstall: a.AutoInstall,
		AssetFilter: a.AssetFilter, InstalledReleaseTag: a.InstalledReleaseTag,
		LatestTag: a.LatestTag, LatestReleaseAt: a.LatestReleaseAt, LatestAsset: a.LatestAsset,
		LatestAssetURL: a.LatestAssetURL, SelectionReason: a.SelectionReason,
		CheckStatus: a.CheckStatus, LastCheckedAt: ts(a.LastCheckedAt), LastInstallAt: ts(a.LastInstallAt),
		LastError: a.LastError, InstallState: a.InstallState, InstallMessage: a.InstallMessage,
		Busy: busy[a.ID], CreatedAt: ts(a.CreatedAt), UpdatedAt: ts(a.UpdatedAt),
	}
}

func (s *Server) appDTO(a store.App, busy map[int64]string) appDTO {
	out := toAppDTO(a, busy)
	out.IconAvailable = s.engine.IconAvailable(a)
	return out
}

// ---------- JSON helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeBody(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func ts(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
