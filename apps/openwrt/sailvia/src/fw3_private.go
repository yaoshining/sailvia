package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// Track the exact saved scope separately from Mihomo. A full fw3 reload can
// remove both sets of chains; only the private plane is repaired automatically.
type privateRuntime struct {
	lan        scope
	downstream bool
	rules      []privateRule
	expected   map[legacyChain][32]byte
	firewall   [32]byte
	closed     bool
}

func privateFirewallDigest(dump string) [32]byte {
	hash := sha256.New()
	for line := range strings.SplitSeq(dump, "\n") {
		switch {
		case strings.HasPrefix(line, ":"):
			policy, _, _ := strings.Cut(line, " [")
			_, _ = io.WriteString(hash, policy+"\n")
		case strings.HasPrefix(line, "*") || strings.HasPrefix(line, "-A "):
			_, _ = io.WriteString(hash, line+"\n")
		}
	}
	var result [32]byte
	copy(result[:], hash.Sum(nil))
	return result
}

func privateFingerprints(dump string) (map[legacyChain][32]byte, error) {
	result := make(map[legacyChain][32]byte, len(privateChains))
	for _, chain := range privateChains {
		hash, present, err := chain.fingerprint(dump)
		if err != nil || !present {
			return nil, fmt.Errorf("无法确认 fw3 私网链 %s", chain.name)
		}
		result[chain] = hash
	}
	return result, nil
}

func missingPrivateChains(dump string, expected map[legacyChain][32]byte) ([]legacyChain, error) {
	var missing []legacyChain
	for _, chain := range privateChains {
		want, ok := expected[chain]
		hash, present, err := chain.fingerprint(dump)
		if !ok || err != nil || present && hash != want {
			return nil, fmt.Errorf("fw3 私网链 %s 已变化或所有权不明，拒绝自动修改", chain.name)
		}
		if !present {
			missing = append(missing, chain)
		}
	}
	return missing, nil
}

// No wildcard deletes, flushes or fw3 reloads. Preflight all additions before
// committing the first; -N and --noflush preserve a concurrent foreign chain.
func repairPrivateChains(expected map[legacyChain][32]byte, dump func() (string, error), install func(legacyChain, bool) error) error {
	before, err := dump()
	if err != nil {
		return err
	}
	missing, err := missingPrivateChains(before, expected)
	if err != nil {
		return err
	}
	for _, test := range []bool{true, false} {
		for _, chain := range missing {
			if err := install(chain, test); err != nil {
				return err
			}
		}
	}
	after, err := dump()
	if err != nil {
		return err
	}
	missing, err = missingPrivateChains(after, expected)
	if err == nil && len(missing) != 0 {
		return errors.New("fw3 私网链在恢复期间再次丢失")
	}
	return err
}

func (p *privateRuntime) checkScope() error {
	lan, err := lanScope(p.lan.device)
	if err != nil {
		return err
	}
	if lan.iface != p.lan.iface {
		return errors.New("LAN 接口已变化，请重新预览私网路径")
	}
	if err := checkBridgeFilters(os.DirFS("/"), lan.iface); err != nil {
		return err
	}
	main, err := readIPv4Routes("main")
	if err != nil {
		return err
	}
	local, err := readIPv4Routes("local")
	if err != nil {
		return err
	}
	tail, err := readTailscaleRoutes()
	if err != nil {
		return err
	}
	// No new peers are added and withdrawn peers keep their terminal rules.
	plan, err := discoverPrivatePlan(lan, p.downstream, main, local, tail, nil, p.lan.private)
	if err != nil {
		return err
	}
	if !samePrivatePlan(plan, p.lan.private) {
		return errors.New("下级路由已变化，请重新预览私网路径")
	}
	return checkConflicts(-1, &p.lan)
}

func restorePrivateAdmission(closeLookup, repair, openLookup func() error) error {
	if err := closeLookup(); err != nil {
		return fmt.Errorf("无法关闭私网查表：%w", err)
	}
	if err := repair(); err != nil {
		return err
	}
	return openLookup()
}

func (p *privateRuntime) reconcile(dump string, dumpErr error) error {
	if dumpErr == nil && !p.closed {
		owned, ownerErr := legacyOwned()
		missing, err := missingPrivateChains(dump, p.expected)
		if owned && ownerErr == nil && err == nil && len(missing) == 0 && privateFirewallDigest(dump) == p.firewall &&
			privatePolicyReady(privateMarker, p.rules) == nil {
			return nil
		}
	}
	var verified [32]byte
	err := restorePrivateAdmission(func() error {
		owned, err := readPrivateRules(privateMarker)
		if err != nil {
			return err
		}
		for _, rule := range p.rules {
			if !slices.Contains(owned, rule) {
				return errors.New("无法确认已生效的私网策略路由所有权")
			}
		}
		return closePrivatePolicy(privateMarker)
	}, func() error {
		if dumpErr != nil {
			return dumpErr
		}
		if err := p.checkScope(); err != nil {
			return err
		}
		owned, err := legacyOwned()
		if err != nil || !owned {
			return errors.New("缺少 fw3 私网所有权标记，拒绝自动修改")
		}
		return repairPrivateChains(p.expected, func() (string, error) {
			dumps, err := legacyDumps()
			if err != nil {
				return "", err
			}
			dump := dumps["iptables"]
			if !strings.Contains(dump, "!fw3") {
				return "", errors.New("firewall3 尚未就绪")
			}
			if err := legacyPrivateResources(dump, true); err != nil {
				return "", err
			}
			verified = privateFirewallDigest(dump)
			return dump, legacyScopeConflict(dump, p.lan, true)
		}, func(chain legacyChain, dryRun bool) error {
			return chain.restore(chain.install(p.lan), dryRun)
		})
	}, func() error {
		return openPrivatePolicy(privateMarker, p.rules)
	})
	p.closed = err != nil
	if err == nil {
		p.firewall = verified
	}
	return err
}
