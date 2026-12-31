package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureDNSRequiresExplicitPrivateMarker(t *testing.T) {
	dir := t.TempDir()
	if enabled, err := captureDNSRequested(dir); enabled || err != nil {
		t.Fatalf("unset attachment marker: %t (%v)", enabled, err)
	}
	path := filepath.Join(dir, dnsCaptureMarker)
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if enabled, err := captureDNSRequested(dir); !enabled || err != nil {
		t.Fatalf("valid attachment marker: %t (%v)", enabled, err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if enabled, err := captureDNSRequested(dir); enabled || err == nil {
		t.Fatalf("insecure attachment marker: %t (%v)", enabled, err)
	}
}

func TestCaptureDNSAvoidsInternalUpstreams(t *testing.T) {
	for _, settings := range []*DNSSettings{
		{Direct: "127.0.0.1:17892"}, {Direct: "127.0.0.1:17893"},
		{NodeResolvers: []NodeDNSPolicy{{Match: "node.example.test", Resolver: " 127.0.0.1:15385 "}}},
		{Remote: "https://dns.example.test:15386/dns-query"},
	} {
		if checkCaptureDNSUpstreams(settings) == nil {
			t.Errorf("accepted private listener as DNS upstream: %#v", settings)
		}
	}
	if err := checkCaptureDNSUpstreams(&DNSSettings{Direct: "system", Remote: "https://dns.example.test/dns-query"}); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureDNSRequiresAnUnambiguousLANAddress(t *testing.T) {
	lan := func(ips string) scope {
		value, err := parseLAN("192.168.81.2", []byte(`{"up":true,"l3_device":"br-lan","ipv4-address":[`+ips+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	const ip = `{"address":"192.168.81.1","mask":24}`
	if got := lan(ip).dnsIPv4; got != netip.MustParseAddr("192.168.81.1") {
		t.Fatalf("unexpected single LAN address: %s", got)
	}
	if lan(ip + `,{"address":"192.168.82.1","mask":24}`).dnsIPv4.IsValid() {
		t.Fatal("selected a REDIRECT target for multi-address LAN")
	}
}
