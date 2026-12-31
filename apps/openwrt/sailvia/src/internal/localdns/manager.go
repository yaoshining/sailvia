// Package localdns manages DNS-only loopback generations and exact records.
// Private management uses Probe; optional captured ingress uses ServeDNS.
package localdns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	maxRecords = 128
	maxStore   = 256 << 10
)

// Record manages one exact IPv4 address. Disabled records reserve their names
// in the store but are not served. Notes never enter a dnsmasq configuration.
type Record struct {
	Name    string `json:"name"`
	IPv4    string `json:"ipv4"`
	Enabled bool   `json:"enabled"`
	Note    string `json:"note,omitempty"`
}

type Snapshot struct {
	Revision uint64   `json:"revision"`
	Enabled  bool     `json:"enabled"`
	Records  []Record `json:"records"`
}

type Options struct {
	StatePath     string
	RuntimeDir    string
	Dnsmasq       string
	Ports         [2]uint16
	Fallback      netip.AddrPort
	ReservedNames []string // caller's existing exact static names and resolver/node endpoints
}

// Manager owns one state file and its private dnsmasq generations. Only one
// manager may own these paths. The optional fallback is the original DNS
// backend on a separate IPv4 loopback port, never the captured ingress.
type Manager struct {
	options  Options
	reserved map[string]bool
	commit   func(string, Snapshot, func() error) error // injectable for failure tests

	updates sync.Mutex // serialized mutations; never held by DNS queries
	mu      sync.Mutex // snapshot/route publication and generation leases
	state   Snapshot
	routes  map[string]netip.Addr
	active  *generation
	closed  bool
}

var ErrRevision = errors.New("managed DNS revision changed")

// Open loads and validates the durable store without starting any processes.
// Call Replay before accepting queries. Until then persisted names remain
// owned (A queries fail closed) and cannot leak through the fallback.
func Open(options Options) (*Manager, error) {
	for _, p := range []string{options.StatePath, options.RuntimeDir, options.Dnsmasq} {
		if !filepath.IsAbs(p) {
			return nil, errors.New("managed DNS requires absolute state, runtime and executable paths")
		}
	}
	if options.Fallback.IsValid() {
		fallbackIP := options.Fallback.Addr()
		port := options.Fallback.Port()
		if !fallbackIP.Is4() || !fallbackIP.IsLoopback() || port < 1024 || port == 17891 || port == 17892 {
			return nil, errors.New("fallback must be a separate IPv4 loopback high port")
		}
	}
	for _, port := range options.Ports {
		if port < 1024 || port == 17891 || port == 17892 || port == options.Fallback.Port() {
			return nil, fmt.Errorf("invalid or reserved managed DNS port %d", port)
		}
	}
	if options.Ports[0] == options.Ports[1] {
		return nil, errors.New("managed DNS needs two distinct ports")
	}
	m := &Manager{options: options, reserved: make(map[string]bool), commit: writeSnapshot}
	for _, name := range options.ReservedNames {
		m.reserved[canonical(name)] = true
	}
	state, err := readSnapshot(options.StatePath)
	if err != nil {
		return nil, err
	}
	state.Records, m.routes, err = m.validate(state.Enabled, state.Records)
	if err != nil {
		return nil, fmt.Errorf("validate saved managed DNS state: %w", err)
	}
	m.state = state
	return m, nil
}

var hostname = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

func canonical(name string) string {
	return strings.TrimSuffix(strings.ToLower(name), ".")
}

func validName(raw string) (string, bool) {
	n := canonical(raw)
	// Reject non-ASCII before canonicalization can fold it into ASCII.
	ok := len(n) <= 253 && strings.IndexFunc(raw, func(r rune) bool { return r > unicode.MaxASCII }) < 0 &&
		hostname.MatchString(n) && !numericName(n) && !reservedName(n)
	return n, ok
}

func reservedName(n string) bool {
	for _, suffix := range []string{"localhost", "local", "in-addr.arpa", "ip6.arpa", "invalid"} {
		if n == suffix || strings.HasSuffix(n, "."+suffix) {
			return true
		}
	}
	return false
}

var reservedIP = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
}

func validIP(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() {
		return false
	}
	for _, p := range reservedIP {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func (m *Manager) validate(enabled bool, records []Record) ([]Record, map[string]netip.Addr, error) {
	if len(records) > maxRecords {
		return nil, nil, fmt.Errorf("managed DNS permits at most %d records", maxRecords)
	}
	out := make([]Record, len(records))
	routes := make(map[string]netip.Addr)
	seen := make(map[string]bool)
	for i, r := range records {
		n, valid := validName(r.Name)
		if !valid || m.reserved[n] {
			return nil, nil, fmt.Errorf("managed DNS record %d: invalid or reserved FQDN", i+1)
		}
		if seen[n] {
			return nil, nil, fmt.Errorf("managed DNS record %d: duplicate FQDN", i+1)
		}
		seen[n] = true
		addr, err := netip.ParseAddr(r.IPv4)
		if err != nil || !validIP(addr) {
			return nil, nil, fmt.Errorf("managed DNS record %d: invalid or reserved IPv4", i+1)
		}
		if len(r.Note) > 256 || !utf8.ValidString(r.Note) || strings.IndexFunc(r.Note, unicode.IsControl) >= 0 {
			return nil, nil, fmt.Errorf("managed DNS record %d: invalid note", i+1)
		}
		r.Name, r.IPv4 = n, addr.String()
		out[i] = r
		if enabled && r.Enabled {
			routes[n] = addr
		}
	}
	return out, routes, nil
}

// Reject even numeric dotted names that a client might interpret as an IP
// literal with leading zeroes or shorthand, rather than as a DNS name.
func numericName(s string) bool {
	return strings.Trim(s, "0123456789.") == ""
}

// Snapshot returns a copy of the last committed settings, not candidate state.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.state
	out.Records = append([]Record{}, out.Records...)
	return out
}

// CheckRecords normalizes and validates a candidate without changing anything.
func (m *Manager) CheckRecords(records []Record) ([]Record, error) {
	normalized, _, err := m.validate(false, records)
	return normalized, err
}

// Running reports whether the last committed generation's child is alive.
func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active.running()
}

// Apply validates and commits a complete replacement using compare-and-swap.
// In-flight queries may complete on the old generation. New queries never
// see a candidate unless it was both verified and durably renamed into place.
func (m *Manager) Apply(ctx context.Context, expected uint64, enabled bool, records []Record) error {
	m.updates.Lock()
	defer m.updates.Unlock()
	if m.closed {
		return errors.New("managed DNS is closed")
	}
	if m.state.Revision != expected || expected == ^uint64(0) {
		return ErrRevision
	}
	records, routes, err := m.validate(enabled, records)
	if err != nil {
		return err
	}
	state := Snapshot{Revision: expected + 1, Enabled: enabled, Records: records}
	candidate, err := m.prepare(ctx, state.Enabled, routes)
	if err != nil {
		return err
	}
	// Flush/rename before publication. Existing DNS traffic can continue on
	// the previous in-memory snapshot while the store is being synced.
	beforeRename := func() error {
		if candidate != nil && !candidate.running() {
			return fmt.Errorf("dnsmasq exited before commit (status %v)", candidate.exit)
		}
		return ctx.Err()
	}
	if err := m.commit(m.options.StatePath, state, beforeRename); err != nil {
		candidate.stop()
		return fmt.Errorf("commit managed DNS state: %w", err)
	}
	m.publish(state, routes, candidate)
	return nil
}

// Replay restores a saved enabled snapshot without modifying its revision.
// On failure routing ownership is unchanged (including after a child crash).
func (m *Manager) Replay(ctx context.Context) error {
	m.updates.Lock()
	defer m.updates.Unlock()
	if m.closed {
		return errors.New("managed DNS is closed")
	}
	if !m.state.Enabled {
		return nil
	}
	if m.active.running() && m.active.probe(ctx, m.active.probeName, probeIP) == nil {
		return nil
	}
	candidate, err := m.prepare(ctx, true, m.routes)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		candidate.stop()
		return err
	}
	m.publish(m.state, m.routes, candidate)
	return nil
}

func (m *Manager) publish(state Snapshot, routes map[string]netip.Addr, next *generation) {
	m.mu.Lock()
	old := m.active
	m.state, m.routes, m.active = state, routes, next
	m.mu.Unlock()
	old.stop()
}

// Close retires owned processes without deleting state; it does not disable
// the module. A caller should stop its DNS ingress before closing.
func (m *Manager) Close() {
	m.updates.Lock()
	defer m.updates.Unlock()
	m.mu.Lock()
	old := m.active
	m.closed, m.active = true, nil
	m.mu.Unlock()
	old.stop()
}

func readSnapshot(path string) (Snapshot, error) {
	var state Snapshot
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxStore {
		return state, errors.New("invalid managed DNS state file")
	}
	f, err := os.Open(path)
	if err != nil {
		return state, err
	}
	defer f.Close()
	// Decode to a pointer so a JSON null cannot silently become default-off.
	var decoded *struct {
		Revision uint64   `json:"revision"`
		Enabled  *bool    `json:"enabled"`
		Records  []Record `json:"records"`
	}
	dec := json.NewDecoder(io.LimitReader(f, maxStore+1))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil || decoded == nil || decoded.Revision == 0 ||
		decoded.Enabled == nil || decoded.Records == nil || dec.Decode(new(any)) != io.EOF {
		return state, errors.New("invalid managed DNS snapshot")
	}
	return Snapshot{Revision: decoded.Revision, Enabled: *decoded.Enabled, Records: decoded.Records}, nil
}

func writeSnapshot(path string, state Snapshot, beforeRename func() error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".localdns-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(state); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := beforeRename(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func loopback(port uint16) string { return "127.0.0.1:" + strconv.Itoa(int(port)) }
