package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"apphub/internal/github"
	"apphub/internal/monitor"
	"apphub/internal/store"
)

type appUpdateInput struct {
	MonitorEnabled *bool   `json:"monitor_enabled"`
	Repo           *string `json:"repo"`
	UseAI          *bool   `json:"use_ai"`
	AutoInstall    *bool   `json:"auto_install"`
	AssetFilter    *string `json:"asset_filter"`
}

func (s *Server) updateApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "应用 id 无效")
		return
	}
	current, err := s.st.GetApp(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	var in appUpdateInput
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误: "+err.Error())
		return
	}
	monitorEnabled := current.MonitorEnabled
	repo := current.Repo
	useAI := current.UseAI
	autoInstall := current.AutoInstall
	assetFilter := current.AssetFilter
	if in.MonitorEnabled != nil {
		monitorEnabled = *in.MonitorEnabled
	}
	if in.Repo != nil {
		repo = *in.Repo
	}
	if in.UseAI != nil {
		useAI = *in.UseAI
	}
	if in.AutoInstall != nil {
		autoInstall = *in.AutoInstall
	}
	if in.AssetFilter != nil {
		assetFilter = *in.AssetFilter
	}
	repo = strings.TrimSpace(repo)
	if repo != "" {
		normalized, err := github.NormalizeRepo(repo)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		repo = normalized
	}
	if monitorEnabled && repo == "" {
		writeErr(w, http.StatusBadRequest, "开启监控前需要填写该应用对应的 GitHub 仓库（owner/repo）")
		return
	}
	updated, err := s.st.UpdateAppConfig(id, monitorEnabled, repo, useAI, autoInstall, assetFilter)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.appDTO(updated, s.engine.Jobs()))
}

func (s *Server) checkApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "应用 id 无效")
		return
	}
	app, err := s.engine.CheckApp(r.Context(), id)
	if errors.Is(err, monitor.ErrBusy) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.appDTO(app, s.engine.Jobs()))
}

// appIcon returns the app's launcher icon, pulling the APK over ADB on first
// request. A 404 simply makes the browser fall back to the generated tile.
func (s *Server) appIcon(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "应用 id 无效")
		return
	}
	png, err := s.engine.GetAppIcon(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(png))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

func (s *Server) installApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "应用 id 无效")
		return
	}
	started, err := s.engine.StartInstall(id)
	if errors.Is(err, monitor.ErrBusy) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !started {
		writeErr(w, http.StatusConflict, "任务未启动")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "jobs": s.engine.Jobs()})
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	jobs := s.engine.Jobs()
	out := make(map[string]string, len(jobs))
	for id, stage := range jobs {
		out[strconv.FormatInt(id, 10)] = stage
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listMonitored(w http.ResponseWriter, r *http.Request) {
	apps, err := s.st.ListMonitoredApps()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	devices, _ := s.st.ListDevices()
	devByID := map[int64]store.Device{}
	for _, d := range devices {
		devByID[d.ID] = d
	}
	jobs := s.engine.Jobs()
	out := make([]appDTO, 0, len(apps))
	for _, a := range apps {
		dto := toAppDTO(a, jobs)
		if d, ok := devByID[a.DeviceID]; ok {
			dto.DeviceName = d.Name
			dto.DeviceAddress = d.Address
			dto.DeviceConnected = d.Connected
		}
		dto.IconAvailable = s.engine.IconAvailable(a)
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) checkAll(w http.ResponseWriter, r *http.Request) {
	apps, err := s.st.ListMonitoredApps()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	started := 0
	for _, a := range apps {
		if s.engine.StartCheck(a.ID) {
			started++
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": started, "total": len(apps)})
}
