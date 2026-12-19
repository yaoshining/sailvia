package main

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	feedURIPrefix = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)
	feedUUID      = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Both YAML mappings and share links contain a colon; neither base64 alphabet
// does. Unwrap at most once, and never retry a malformed document as links.
func parseFeed(blob []byte) ([]map[string]any, error) {
	if len(blob) > maxInput {
		return nil, errors.New("订阅内容超过 4 MiB")
	}
	bom := []byte("\xef\xbb\xbf")
	blob = bytes.TrimPrefix(blob, bom)
	if bytes.IndexByte(blob, ':') < 0 {
		blob = bytes.TrimPrefix(decodeFeed64(bytes.Trim(blob, " \t\r\n")), bom)
	}
	if len(blob) == 0 || !utf8.Valid(blob) {
		return nil, errors.New("订阅内容为空或编码无效")
	}
	// Preserve indentation and trailing whitespace in YAML block scalars.
	if !feedURIPrefix.Match(bytes.TrimLeft(blob, " \t\r\n")) {
		return parseNodes(blob)
	}

	seen := make(map[string]bool)
	var nodes []map[string]any
	line := 0
	for raw := range bytes.Lines(blob) {
		line++
		raw = bytes.Trim(raw, " \t\r\n")
		if len(raw) == 0 {
			continue
		}
		if len(nodes) == maxNodes || len(raw) > 16<<10 {
			return nil, errors.New("单条订阅最多 1024 个节点，每行最多 16 KiB")
		}
		node := parseFeedURI(string(raw), len(nodes)+1, seen)
		if node == nil || !validNode(node, seen) {
			// URL, base64 and conversion errors can include the entire credential.
			return nil, fmt.Errorf("订阅第 %d 行的节点无效或含不支持的协议、参数", line)
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func decodeFeed64(raw []byte) []byte {
	enc := base64.StdEncoding
	if bytes.ContainsAny(raw, "-_") {
		enc = base64.URLEncoding
	}
	if !bytes.HasSuffix(raw, []byte("=")) {
		enc = enc.WithPadding(base64.NoPadding)
	}
	buf := make([]byte, enc.DecodedLen(len(raw)))
	n, err := enc.Strict().Decode(buf, raw)
	if err != nil {
		return nil
	}
	return buf[:n]
}

func feedText(s string) bool {
	return len(s) <= 4096 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func feedHost(s string) bool {
	if ip, err := netip.ParseAddr(s); err == nil {
		return ip.Zone() == ""
	}
	return len(s) <= 253 && strings.Trim(s, "0123456789.") != "" && domainName.MatchString(strings.ToLower(strings.TrimSuffix(s, ".")))
}

func parseFeedURI(line string, index int, seen map[string]bool) map[string]any {
	kind, rest, ok := strings.Cut(line, "://")
	kind = strings.ToLower(kind)
	if !ok || (kind != "ss" && kind != "vless" && kind != "anytls") {
		return nil
	}
	rest, fragment, _ := strings.Cut(rest, "#")
	name, err := url.PathUnescape(fragment)
	if err != nil || !feedText(name) || strings.ContainsAny(rest, " \t\r\n\\") {
		return nil
	}
	if name == "" {
		name = fmt.Sprintf("%s %d", strings.ToUpper(kind), index)
	}
	// Repeated remarks are common in share links. Never derive a display
	// name from an address or credential, even when no remark is supplied.
	for base, n := name, 2; seen[name]; n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		for len(base)+len(suffix) > 128 {
			_, width := utf8.DecodeLastRuneInString(base)
			base = base[:len(base)-width]
		}
		name = base + suffix
	}

	authority, query, _ := strings.Cut(rest, "?")
	params := feedQuery(query)
	if params == nil {
		return nil
	}
	user, endpoint, hasUser := strings.Cut(strings.TrimSuffix(authority, "/"), "@")
	if strings.Contains(user, "/") && (kind != "ss" || strings.Contains(user, ":")) {
		return nil
	}
	user, err = url.PathUnescape(user)
	if err != nil || user == "" || !feedText(user) {
		return nil
	}
	// SIP002 encodes just method:password. Older SS links encode the
	// entire authority, including the endpoint. Preserve '@' in passwords.
	if kind == "ss" && !strings.Contains(user, ":") {
		user = string(decodeFeed64([]byte(user)))
		if !hasUser {
			at := strings.LastIndexByte(user, '@')
			if at < 0 {
				return nil
			}
			user, endpoint = user[:at], user[at+1:]
		}
	}
	host, portText, err := net.SplitHostPort(endpoint)
	if err != nil || !feedHost(host) || strings.HasPrefix(endpoint, "[") != strings.Contains(host, ":") {
		return nil
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return nil
	}
	udp, ok := params.flag("udp", true)
	if !ok {
		return nil
	}
	node := map[string]any{"name": name, "type": kind, "server": host, "port": int(port), "udp": udp}
	if kind == "ss" {
		ok = feedSS(node, user, params)
	} else {
		ok = feedTLS(node, user, params)
	}
	if !ok || len(params) != 0 {
		return nil
	}
	return node
}

// Each protocol consumes only options it actually implements. Decoding pairs
// separately also supports literal ';' separators in SIP003 plugin strings.
type feedParams map[string]string

func feedQuery(raw string) feedParams {
	p := make(feedParams)
	if raw == "" {
		return p
	}
	for pair := range strings.SplitSeq(raw, "&") {
		k, v, ok := strings.Cut(pair, "=")
		key, keyErr := url.QueryUnescape(k)
		value, valueErr := url.QueryUnescape(v)
		if !ok || keyErr != nil || valueErr != nil || !feedText(value) || (value == "" && key != "sid" && key != "flow") {
			return nil
		}
		switch key {
		case "allowInsecure", "allow_insecure", "skip-cert-verify":
			key = "insecure"
		case "serverName", "servername":
			key = "sni"
		}
		if _, duplicate := p[key]; duplicate {
			return nil
		}
		p[key] = value
	}
	return p
}

func (p feedParams) take(key string) string {
	v := p[key]
	delete(p, key)
	return v
}

func (p feedParams) flag(key string, fallback bool) (bool, bool) {
	switch p.take(key) {
	case "":
		return fallback, true
	case "0", "false":
		return false, true
	case "1", "true":
		return true, true
	default:
		return false, false
	}
}

func feedSS(node map[string]any, user string, p feedParams) bool {
	cipher, password, ok := strings.Cut(user, ":")
	if !ok || password == "" || !feedText(password) {
		return false
	}
	switch cipher {
	case "aes-128-gcm", "aes-192-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305",
		"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
		"aes-128-ctr", "aes-192-ctr", "aes-256-ctr", "aes-128-cfb", "aes-192-cfb", "aes-256-cfb", "chacha20-ietf":
		node["cipher"], node["password"] = cipher, password
	default:
		return false
	}
	plugin := p.take("plugin")
	if plugin == "" {
		return true
	}
	kind, opts, _ := strings.Cut(plugin, ";")
	if kind != "obfs-local" && kind != "simple-obfs" {
		return false
	}
	var mode, host string
	for pair := range strings.SplitSeq(opts, ";") {
		key, value, _ := strings.Cut(pair, "=")
		switch {
		case key == "obfs" && mode == "" && (value == "http" || value == "tls"):
			mode = value
		case key == "obfs-host" && host == "" && feedHost(value):
			host = value
		default:
			return false
		}
	}
	options := map[string]any{"mode": mode}
	if host != "" {
		options["host"] = host
	}
	node["plugin"], node["plugin-opts"] = "obfs", options
	return mode != ""
}

func feedTLS(node map[string]any, user string, p feedParams) bool {
	switch p.take("type") {
	case "", "tcp", "raw":
	default:
		return false
	}
	security, sni, fp := p.take("security"), p.take("sni"), p.take("fp")
	if sni != "" && !feedHost(sni) {
		return false
	}
	insecure, ok := p.flag("insecure", false)
	if !ok || (insecure && security == "reality") {
		return false
	}
	node["skip-cert-verify"] = insecure
	if alpn := p.take("alpn"); alpn != "" {
		protocols := strings.Split(alpn, ",")
		if len(protocols) > 128 || slices.ContainsFunc(protocols, func(s string) bool {
			return len(s) == 0 || len(s) > 255 || strings.Contains(s, " ")
		}) {
			return false
		}
		node["alpn"] = protocols
	}
	if fp == "" && security == "reality" {
		fp = "chrome"
	}
	switch fp {
	case "":
	case "chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized":
		node["client-fingerprint"] = fp
	default:
		return false
	}
	if node["type"] == "anytls" {
		node["password"] = user
		if sni != "" {
			node["sni"] = sni
		}
		return security == "" || security == "tls"
	}

	encryption, header := p.take("encryption"), p.take("headerType")
	if !feedUUID.MatchString(user) || (encryption != "" && encryption != "none") || (header != "" && header != "none") {
		return false
	}
	node["uuid"], node["network"], node["tls"] = user, "tcp", true
	if sni != "" {
		node["servername"] = sni
	}
	if flow := p.take("flow"); flow != "" {
		if flow != "xtls-rprx-vision" {
			return false
		}
		node["flow"] = flow
	}
	if security == "tls" {
		return true
	}
	if security != "reality" || sni == "" {
		return false
	}
	key, sid := strings.TrimSuffix(p.take("pbk"), "="), p.take("sid")
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(key)
	if err != nil || len(decoded) != 32 || len(sid) > 16 {
		return false
	}
	if _, err := hex.DecodeString(sid); err != nil {
		return false
	}
	node["reality-opts"] = map[string]any{"public-key": key, "short-id": sid}
	return true
}
