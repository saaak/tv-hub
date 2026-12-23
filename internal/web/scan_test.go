package web

import (
	"reflect"
	"testing"
)

func TestParseScanCIDR(t *testing.T) {
	p, err := parseScanCIDR("192.168.1.0/24")
	if err != nil {
		t.Fatal(err)
	}
	if p.String() != "192.168.1.0/24" {
		t.Fatalf("prefix = %s", p)
	}
	p, err = parseScanCIDR("192.168.1.55")
	if err != nil {
		t.Fatal(err)
	}
	if p.String() != "192.168.1.0/24" {
		t.Fatalf("bare IP prefix = %s", p)
	}
	if _, err := parseScanCIDR("8.8.8.0/24"); err == nil {
		t.Fatal("public CIDR should be rejected")
	}
	if _, err := parseScanCIDR("10.0.0.0/8"); err == nil {
		t.Fatal("too large CIDR should be rejected")
	}
}

func TestPrefixHosts(t *testing.T) {
	p, _ := parseScanCIDR("192.168.1.0/30")
	hosts := prefixHosts(p)
	want := []string{"192.168.1.1", "192.168.1.2"}
	got := make([]string, 0, len(hosts))
	for _, h := range hosts {
		got = append(got, h.String())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts = %v, want %v", got, want)
	}
}

func TestParseMDNSConnectServices(t *testing.T) {
	raw := `List of discovered mdns services
adb-ABC123-XYZ	_adb-tls-connect._tcp	192.168.1.6:37215
adb-ABC123-PAIR	_adb-tls-pairing._tcp	192.168.1.6:40123
adb-DEF456-UVW	_adb-tls-connect._tcp	192.168.1.9:45555
`
	got := parseMDNSConnectServices(raw)
	want := []string{"192.168.1.6:37215", "192.168.1.9:45555"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mdns services = %v, want %v", got, want)
	}
}
