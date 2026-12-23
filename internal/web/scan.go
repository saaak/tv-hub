package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"apphub/internal/store"
)

const (
	defaultADBPort   = 5555
	maxScanHosts     = 1024
	scanDialTimeout  = 300 * time.Millisecond
	scanConcurrency  = 64
	scanOverallLimit = 25 * time.Second
)

type lanScanRequest struct {
	CIDR string `json:"cidr"`
	Port int    `json:"port"`
}

type lanScanCandidate struct {
	Address            string `json:"address"`
	IP                 string `json:"ip"`
	Port               int    `json:"port"`
	Source             string `json:"source"`
	Existing           bool   `json:"existing"`
	ExistingDeviceID   int64  `json:"existing_device_id,omitempty"`
	ExistingDeviceName string `json:"existing_device_name,omitempty"`
}

type lanScanResponse struct {
	CIDRs      []string           `json:"cidrs"`
	Scanned    int                `json:"scanned"`
	Candidates []lanScanCandidate `json:"candidates"`
	Notes      []string           `json:"notes,omitempty"`
}

func addrToUint32(a netip.Addr) uint32 {
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func uint32ToAddr(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// parseScanCIDR accepts a private IPv4 CIDR (or a bare IPv4 address, which is
// treated as a /24) and rejects networks that would be too large to scan.
func parseScanCIDR(raw string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Prefix{}, errors.New("请填写要扫描的网段，例如 192.168.1.0/24")
	}
	if !strings.Contains(s, "/") {
		addr, err := netip.ParseAddr(s)
		if err != nil || !addr.Is4() {
			return netip.Prefix{}, errors.New("网段格式应为 CIDR（例如 192.168.1.0/24）")
		}
		s = addr.String() + "/24"
	}
	p, err := netip.ParsePrefix(s)
	if err != nil || !p.Addr().Is4() {
		return netip.Prefix{}, errors.New("网段格式应为 IPv4 CIDR（例如 192.168.1.0/24）")
	}
	p = p.Masked()
	if !p.Addr().IsPrivate() {
		return netip.Prefix{}, errors.New("只支持扫描局域网私有网段（10.x / 172.16-31.x / 192.168.x）")
	}
	if p.Bits() < 22 {
		return netip.Prefix{}, errors.New("网段过大，最多扫描 /22（约 1024 个地址）")
	}
	return p, nil
}

func autoScanPrefixes() []netip.Prefix {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []netip.Prefix
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || !ip4.IsPrivate() {
				continue
			}
			ones, bits := ipNet.Mask.Size()
			if bits != 32 || ones <= 0 {
				continue
			}
			// Scan at most a /24 around the interface address.
			if ones < 24 {
				ip4 = ip4.Mask(net.CIDRMask(24, 32))
				ones = 24
			}
			p, err := netip.ParsePrefix(fmt.Sprintf("%s/%d", ip4.String(), ones))
			if err != nil {
				continue
			}
			p = p.Masked()
			if !p.Addr().IsPrivate() || p.Bits() < 22 || seen[p.String()] {
				continue
			}
			seen[p.String()] = true
			out = append(out, p)
		}
	}
	return out
}

// isVirtualInterface skips Docker bridges, VPN tunnels and other virtual
// adapters so automatic discovery stays on the real LAN.
func isVirtualInterface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range []string{"docker", "br-", "veth", "virbr", "tailscale", "tun", "wg", "zt"} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

func prefixHosts(p netip.Prefix) []netip.Addr {
	start := addrToUint32(p.Addr())
	count := uint32(1) << (32 - p.Bits())
	if count <= 2 {
		if count == 1 {
			return []netip.Addr{p.Addr()}
		}
		return nil
	}
	out := make([]netip.Addr, 0, count-2)
	for v := start + 1; v < start+count-1; v++ {
		out = append(out, uint32ToAddr(v))
	}
	return out
}

var hostPortPattern = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}:\d+`)

// parseMDNSConnectServices extracts wireless debugging connect endpoints from
// `adb mdns services` output.
func parseMDNSConnectServices(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "_adb-tls-connect._tcp") {
			continue
		}
		match := hostPortPattern.FindString(line)
		if match == "" || seen[match] {
			continue
		}
		host, portStr, err := net.SplitHostPort(match)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is4() {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		seen[match] = true
		out = append(out, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	}
	return out
}

func (s *Server) scanLAN(w http.ResponseWriter, r *http.Request) {
	var in lanScanRequest
	if err := decodeBody(r, &in); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "请求格式错误: "+err.Error())
		return
	}
	port := in.Port
	if port == 0 {
		port = defaultADBPort
	}
	if port < 1 || port > 65535 {
		writeErr(w, http.StatusBadRequest, "端口无效")
		return
	}

	var prefixes []netip.Prefix
	if strings.TrimSpace(in.CIDR) != "" {
		p, err := parseScanCIDR(in.CIDR)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		prefixes = []netip.Prefix{p}
	} else {
		prefixes = autoScanPrefixes()
		if len(prefixes) == 0 {
			writeErr(w, http.StatusBadRequest, "未检测到局域网网段，请手动填写 CIDR（例如 192.168.1.0/24）")
			return
		}
	}

	var hosts []netip.Addr
	cidrs := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		cidrs = append(cidrs, p.String())
		hosts = append(hosts, prefixHosts(p)...)
	}
	if len(hosts) > maxScanHosts {
		hosts = hosts[:maxScanHosts]
	}

	ctx, cancel := context.WithTimeout(r.Context(), scanOverallLimit)
	defer cancel()

	candidates := map[string]lanScanCandidate{}
	var mu sync.Mutex
	addCandidate := func(addr, source string) {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return
		}
		p, _ := strconv.Atoi(portStr)
		key := net.JoinHostPort(host, strconv.Itoa(p))
		mu.Lock()
		if _, ok := candidates[key]; !ok {
			candidates[key] = lanScanCandidate{
				Address: key, IP: host, Port: p, Source: source,
			}
		}
		mu.Unlock()
	}

	mdnsCh := make(chan []string, 1)
	go func() {
		if s.adb == nil {
			mdnsCh <- nil
			return
		}
		mctx, mcancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer mcancel()
		mdnsCh <- parseMDNSConnectServices(s.adb.MDNSServices(mctx))
	}()

	addrStr := strconv.Itoa(port)
	jobs := make(chan netip.Addr)
	workers := scanConcurrency
	if workers > len(hosts) {
		workers = len(hosts)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dialer := net.Dialer{Timeout: scanDialTimeout}
			for ip := range jobs {
				if ctx.Err() != nil {
					return
				}
				address := net.JoinHostPort(ip.String(), addrStr)
				conn, err := dialer.DialContext(ctx, "tcp", address)
				if err != nil {
					continue
				}
				_ = conn.Close()
				addCandidate(address, "tcp")
			}
		}()
	}
	for _, ip := range hosts {
		select {
		case jobs <- ip:
		case <-ctx.Done():
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()

	for _, address := range <-mdnsCh {
		addCandidate(address, "mdns")
	}

	devices, _ := s.st.ListDevices()
	existingByAddr := map[string]store.Device{}
	for _, d := range devices {
		existingByAddr[strings.ToLower(strings.TrimSpace(d.Address))] = d
	}

	out := make([]lanScanCandidate, 0, len(candidates))
	for _, c := range candidates {
		if d, ok := existingByAddr[strings.ToLower(c.Address)]; ok {
			c.Existing = true
			c.ExistingDeviceID = d.ID
			c.ExistingDeviceName = d.Name
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		ai, errI := netip.ParseAddr(out[i].IP)
		aj, errJ := netip.ParseAddr(out[j].IP)
		if errI == nil && errJ == nil {
			vi, vj := addrToUint32(ai), addrToUint32(aj)
			if vi != vj {
				return vi < vj
			}
		}
		return out[i].Address < out[j].Address
	})

	resp := lanScanResponse{
		CIDRs:      cidrs,
		Scanned:    len(hosts),
		Candidates: out,
	}
	if len(out) == 0 {
		resp.Notes = append(resp.Notes, "未发现开放 ADB 端口的设备；请确认电视已打开网络调试并与 NAS 在同一局域网")
	}
	writeJSON(w, http.StatusOK, resp)
}
