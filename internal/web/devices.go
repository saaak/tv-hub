package web

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
)

type deviceInput struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	PairPort string `json:"pair_port"`
	PairCode string `json:"pair_code"`
}

func normalizeAddress(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("请填写设备地址（IP:端口）")
	}
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
		if slash := strings.Index(s, "/"); slash >= 0 {
			s = s[:slash]
		}
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		if strings.Contains(err.Error(), "missing port") {
			host = s
			port = "5555"
		} else {
			return "", fmt.Errorf("设备地址格式应为 IP:端口，例如 192.168.1.50:5555")
		}
	}
	if host == "" {
		return "", fmt.Errorf("设备地址缺少 IP")
	}
	host = strings.Trim(host, "[]")
	if err := validatePort(port); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, port), nil
}

func validatePort(port string) error {
	n, err := strconv.Atoi(strings.TrimSpace(port))
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("端口无效: %q", port)
	}
	return nil
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.st.ListDevices()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]deviceDTO, 0, len(devices))
	for _, d := range devices {
		out = append(out, s.deviceDTO(d))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createDevice(w http.ResponseWriter, r *http.Request) {
	var in deviceInput
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误: "+err.Error())
		return
	}
	address, err := normalizeAddress(in.Address)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = address
	}
	pairCode := strings.TrimSpace(in.PairCode)
	pairPort := strings.TrimSpace(in.PairPort)
	if pairCode != "" || pairPort != "" {
		if pairCode == "" || pairPort == "" {
			writeErr(w, http.StatusBadRequest, "配对码与配对端口需同时填写")
			return
		}
		if err := validatePort(pairPort); err != nil {
			writeErr(w, http.StatusBadRequest, "配对端口无效")
			return
		}
		host, _, _ := net.SplitHostPort(address)
		if err := s.adb.Pair(r.Context(), net.JoinHostPort(host, pairPort), pairCode); err != nil {
			writeErr(w, http.StatusBadRequest, "ADB 配对失败: "+err.Error())
			return
		}
	}
	d, err := s.st.EnsureDevice(name, address)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if refreshed, refreshErr := s.engine.RefreshDevice(r.Context(), d.ID); refreshErr == nil {
		d = refreshed
	} else if reloaded, err := s.st.GetDevice(d.ID); err == nil {
		d = reloaded
	}
	writeJSON(w, http.StatusOK, s.deviceDTO(d))
}

func (s *Server) refreshDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "设备 id 无效")
		return
	}
	d, err := s.engine.RefreshDevice(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "刷新设备失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.deviceDTO(d))
}

func (s *Server) disconnectDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "设备 id 无效")
		return
	}
	d, err := s.st.GetDevice(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	d, err = s.engine.DisconnectDevice(r.Context(), d.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.deviceDTO(d))
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "设备 id 无效")
		return
	}
	if _, err := s.st.GetDevice(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if err := s.st.DeleteDevice(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) listDeviceApps(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "设备 id 无效")
		return
	}
	d, err := s.st.GetDevice(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	apps, err := s.st.ListApps(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	jobs := s.engine.Jobs()
	out := make([]appDTO, 0, len(apps))
	for _, a := range apps {
		dto := toAppDTO(a, jobs)
		dto.DeviceConnected = d.Connected
		dto.IconAvailable = s.engine.IconAvailable(a)
		out = append(out, dto)
	}
	// Fill missing icons in the background; the list response itself only
	// serves already-cached icons, so opening the list never blocks on ADB.
	s.engine.StartIconPrefetch(id)
	writeJSON(w, http.StatusOK, out)
}
