package discover

import (
	"net"
	"testing"
)

func TestIsPublicIPBlocksCGNATAndSpecialRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",      // RFC 6598 CGNAT / Tailscale
		"100.127.255.254", // RFC 6598 upper bound
		"192.0.0.1",       // IETF protocol
		"192.0.2.1",       // TEST-NET-1
		"198.18.0.1",      // Benchmarking
		"198.51.100.1",    // TEST-NET-2
		"203.0.113.1",     // TEST-NET-3
		"240.0.0.1",       // Reserved
		"::1",
		"fe80::1",
		"fc00::1",
		"100::1",        // Discard-Only
		"2001:db8::1",   // Documentation
		"64:ff9b::1",    // NAT64
		"64:ff9b:1::1",  // Local NAT64
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("failed to parse %q", s)
		}
		if isPublicIP(ip) {
			t.Errorf("isPublicIP(%s) = true, want false", s)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:4700:4700::1111",
	}
	for _, s := range allowed {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("failed to parse %q", s)
		}
		if !isPublicIP(ip) {
			t.Errorf("isPublicIP(%s) = false, want true", s)
		}
	}
}
