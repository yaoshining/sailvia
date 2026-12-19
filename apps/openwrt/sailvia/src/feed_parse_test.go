package main

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

const (
	feedTestUUID = "01234567-89ab-4cde-8fab-0123456789ab"
	feedTestVL   = "vless://" + feedTestUUID + "@vless.test:443?"
	feedTestAT   = "anytls://fixture-secret@hidden.test:443"
)

func TestFeedClashBoundary(t *testing.T) {
	const doc = `# https://untrusted.test/
proxies:
  - {name: Test, type: http, server: example.test, port: 80, dialer-proxy: ignored}
proxy-groups: [{name: Injected, type: select, proxies: [Test]}]
rules: [MATCH,REJECT]
external-controller: 0.0.0.0:9090
`
	want := []map[string]any{{"name": "Test", "type": "http", "server": "example.test", "port": 80}}
	for _, raw := range []string{doc, "\ufeff" + doc, base64.StdEncoding.EncodeToString([]byte(doc))} {
		got, err := parseFeed([]byte(raw))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("inline proxies: %v, %v", got, err)
		}
	}
	const block = "proxies:\n  - {name: A, type: http, server: a.test, port: 80}\n  - name: B\n    type: http\n    server: b.test\n    port: 81\n    password: |+\n      fixture  \n\n"
	if got, err := parseFeed([]byte(block)); err != nil || len(got) != 2 || got[1]["password"] != "fixture  \n\n" {
		t.Fatal("YAML block scalar was modified")
	}
	for _, invalid := range []string{
		doc + "---\n" + doc,
		doc + "proxies: []\n",
		"proxies: [&a {name: A, type: http, server: hidden.test, port: 80}, *a]",
		"proxies: [{name: A, type: http, server: hidden.test, port: 80, port: 81}]",
		"proxy-providers: {p: {url: 'https://hidden.test/fixture-secret'}}",
		"proxies: [{name: A, type: http, server: hidden.test, port: 80}, {name: A, type: http, server: b.test, port: 81}]",
	} {
		rejectFeed(t, invalid)
	}
}

func TestFeedShareLinks(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	encodedUser := base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:p@ss:+#"))
	legacy := base64.StdEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:p@ss%25@ss.test:8388"))
	lines := []string{
		"ss://" + encodedUser + "@[2001:db8::1]:443/?plugin=" + url.QueryEscape("obfs-local;obfs=http;obfs-host=cdn.test") + "#%E6%B5%8B%E8%AF%95%20A",
		"ss://aes-128-gcm:p%40ss%3A%2B%23@ss.test:8443?udp=0&plugin=simple-obfs;obfs-host=cdn.test;obfs=tls#B",
		"ss://" + legacy + "#C",
		feedTestVL + "type=raw&headerType=none&encryption=none&security=reality&sni=cover.test&fp=firefox&pbk=" + key + "&sid=12ab&flow=xtls-rprx-vision#D",
		feedTestVL + "type=tcp&security=tls&sni=cover.test&alpn=h2%2Chttp%2F1.1&flow=xtls-rprx-vision&allowInsecure=0#E",
		"anytls://p%40ss%2F%3A+%23@any.test:443/?security=tls&sni=cover.test&fp=chrome&insecure=true#F+%20🚀",
	}
	want := []map[string]any{
		{"name": "测试 A", "type": "ss", "server": "2001:db8::1", "port": 443, "udp": true, "cipher": "aes-256-gcm", "password": "p@ss:+#", "plugin": "obfs", "plugin-opts": map[string]any{"mode": "http", "host": "cdn.test"}},
		{"name": "B", "type": "ss", "server": "ss.test", "port": 8443, "udp": false, "cipher": "aes-128-gcm", "password": "p@ss:+#", "plugin": "obfs", "plugin-opts": map[string]any{"mode": "tls", "host": "cdn.test"}},
		{"name": "C", "type": "ss", "server": "ss.test", "port": 8388, "udp": true, "cipher": "chacha20-ietf-poly1305", "password": "p@ss%25"},
		{"name": "D", "type": "vless", "server": "vless.test", "port": 443, "udp": true, "uuid": feedTestUUID, "network": "tcp", "tls": true, "servername": "cover.test", "skip-cert-verify": false, "flow": "xtls-rprx-vision", "client-fingerprint": "firefox", "reality-opts": map[string]any{"public-key": key, "short-id": "12ab"}},
		{"name": "E", "type": "vless", "server": "vless.test", "port": 443, "udp": true, "uuid": feedTestUUID, "network": "tcp", "tls": true, "servername": "cover.test", "skip-cert-verify": false, "flow": "xtls-rprx-vision", "alpn": []string{"h2", "http/1.1"}},
		{"name": "F+ 🚀", "type": "anytls", "server": "any.test", "port": 443, "udp": true, "password": "p@ss/:+#", "sni": "cover.test", "client-fingerprint": "chrome", "skip-cert-verify": true},
	}
	plain := "\ufeff\r\n" + strings.Join(lines, "\r\n\r\n") + "\r\n"
	inputs := []string{plain}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		encoded := enc.EncodeToString([]byte(plain))
		inputs = append(inputs, encoded[:76]+"\r\n"+encoded[76:])
	}
	for i, input := range inputs {
		nodes, err := parseFeed([]byte(input))
		if err != nil || !reflect.DeepEqual(nodes, want) {
			t.Fatalf("encoding %d: got %#v, %v", i, nodes, err)
		}
	}
}

func TestFeedNamesAndBounds(t *testing.T) {
	input := feedTestAT + "#A\n" + feedTestAT + "#A%20(2)\n" + feedTestAT + "#A\n" + feedTestAT
	for range 2 {
		nodes, err := parseFeed([]byte(input))
		if err != nil || !reflect.DeepEqual(nodeNames(nodes), []string{"A", "A (2)", "A (3)", "ANYTLS 4"}) {
			t.Fatalf("ambiguous or sensitive names: %v, %v", nodeNames(nodes), err)
		}
	}
	long := feedTestAT + "#" + strings.Repeat("测", 42) + "AB"
	if got, err := parseFeed([]byte(long + "\n" + long)); err != nil || len(got) != 2 || got[1]["name"] != strings.Repeat("测", 41)+" (2)" {
		t.Fatal("duplicate remark broke UTF-8 or exceeded the name limit")
	}
	var list strings.Builder
	for i := range maxNodes {
		fmt.Fprintf(&list, "%s#node-%d\n", feedTestAT, i)
	}
	if nodes, err := parseFeed([]byte(list.String())); err != nil || len(nodes) != maxNodes {
		t.Fatalf("max nodes: %d, %v", len(nodes), err)
	}
	rejectFeed(t, list.String()+feedTestAT)
	rejectFeed(t, strings.Repeat(" ", maxInput)+feedTestAT)
	rejectFeed(t, feedTestAT+"#"+strings.Repeat("x", 129))
	rejectFeed(t, "anytls://"+strings.Repeat("x", 4097)+"@hidden.test:443")
	rejectFeed(t, feedTestAT+"?a="+strings.Repeat("x", 16<<10))
}

func TestFeedInvalidLinkFailsWholeBatch(t *testing.T) {
	const ss = "ss://aes-256-gcm:fixture-secret@hidden.test:80?plugin="
	reality := feedTestVL + "security=reality&sni=cover.test&pbk=" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	for i, bad := range []string{
		"not a link", "# comment", "https://hidden.test/fixture-secret", "vmess://fixture-secret", "proxies: []",
		"anytls://@hidden.test:443", "anytls://fixture-secret@hidden.test", "anytls://fixture-secret@hidden.test:65536",
		"anytls://%00@hidden.test:443", "anytls://fixture-secret@@hidden.test:443", "anytls://fixture-secret@bad/host:443",
		"anytls://fixture-secret@[hidden.test]:443", "anytls://fixture-secret@[fe80::1%25eth0]:443",
		feedTestAT + "/path", feedTestAT + "#DIRECT", feedTestAT + "#Sailvia%20Proxy", feedTestAT + "#x%2CDIRECT",
		feedTestAT + "#%0A", feedTestAT + "#%FF", feedTestAT + "#%zz", feedTestAT + "?sni=%zz", feedTestAT + "?sni=x%0d%0a",
		feedTestAT + "?sni=a&sni=b", feedTestAT + "?allowInsecure=1&insecure=0", feedTestAT + "?insecure=maybe",
		feedTestAT + "?security=none", feedTestAT + "?alpn=h2,,http/1.1", feedTestAT + "?unknown=fixture-secret",
		"ss://bad-base64!@hidden.test:80", "ss://aes-256-gcm:@hidden.test:80", "ss://none:fixture-secret@hidden.test:80",
		ss + "v2ray-plugin", ss + "obfs-local;obfs=ws", ss + "simple-obfs;obfs=tls;obfs=http", ss + "obfs-local;obfs=http;extra=1",
		ss + "obfs-local;obfs=http;obfs-host=bad%0Aheader", ss + "obfs-local;obfs-host=cdn.test",
		"vless://fixture-secret@hidden.test:443?security=tls", feedTestVL + "security=none", feedTestVL + "type=tcp",
		feedTestVL + "type=ws&security=tls", feedTestVL + "encryption=other&security=tls", feedTestVL + "headerType=http&security=tls",
		feedTestVL + "security=tls&flow=unknown", feedTestVL + "security=tls&sid=01", feedTestVL + "security=tls&fp=unknown",
		feedTestVL + "security=reality&sni=cover.test", feedTestVL + "security=reality&sni=cover.test&pbk=bad",
		reality + "&sid=xyz", reality + "&sid=123", reality + "&sid=0123456789abcdef11", reality + "&insecure=1", reality + "&spx=%2Funsupported",
	} {
		t.Run(fmt.Sprintf("case-%02d", i+1), func(t *testing.T) {
			batch := feedTestAT + "#Good\n" + bad + "\n" + feedTestAT + "#Last"
			rejectFeed(t, batch)
			rejectFeed(t, base64.RawURLEncoding.EncodeToString([]byte(batch)))
		})
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(feedTestAT))
	for _, invalid := range []string{"", "\r\n\t", encoded + "!", base64.RawURLEncoding.EncodeToString([]byte(encoded)), feedTestAT + "#\xff"} {
		rejectFeed(t, invalid)
	}
}

func rejectFeed(t *testing.T, input string) {
	t.Helper()
	nodes, err := parseFeed([]byte(input))
	if err == nil || nodes != nil {
		t.Fatalf("expected atomic failure, got %d nodes, %v", len(nodes), err)
	}
	for _, sensitive := range []string{"fixture-secret", "hidden.test", "cover.test", feedTestUUID, "://"} {
		if strings.Contains(err.Error(), sensitive) {
			t.Fatal("feed error leaked a credential or endpoint")
		}
	}
}
