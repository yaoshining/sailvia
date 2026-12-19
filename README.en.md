<h1 align="center">
  <img src="./assets/logo-en.svg" alt="Sailvia" width="288">
</h1>

<p align="center"><strong>See where each connection goes, and why.</strong></p>
<p align="center"><a href="./README.md">简体中文</a> · English</p>

Sailvia is a rule-based proxy client in development. The first release targets OpenWrt, with desktop and mobile clients planned for later.

When a download slows down on one device or a website takes an unexpected route, Sailvia aims to answer three questions: **Which rule matched? Which policy group was selected? Which node actually handled the connection?**

## Planned features for OpenWrt

- **Import subscriptions**: Use existing Clash and Mihomo subscriptions and rules with Mihomo as the proxy core.
- **Configure routing**: Set rules by domain, IP address, GeoSite, GeoIP, or source device and adjust their priority.
- **Inspect connection paths**: See the matched rule, selected policy group, and actual outbound node in LuCI without digging through logs.
- **Update configurations safely**: Validate changes before applying them and restore the last working configuration if an update fails.

## Repository layout

```text
apps/
  openwrt/
    luci-app-sailvia/   LuCI management interface
    sailvia/            Router service and Mihomo configuration
  desktop/              Reserved for desktop clients
    macos/              macOS
    windows/            Windows
  mobile/               Reserved for mobile clients
    ios/                iOS
    android/            Android
    harmonyos/          HarmonyOS
shared/
  schemas/              Cross-platform data schemas
  fixtures/             Shared test cases and sample data
assets/                 Logos and other brand assets
docs/                   Design and development notes
scripts/                Repository-wide scripts
```

See the [OpenWrt package layout](./docs/openwrt.md) (in Chinese) for details on the first release.

## Project specifications

Use [OpenSpec](./openspec/config.yaml) for product changes, design, tasks, and acceptance criteria. Current proposal: [OpenWrt MVP](./openspec/changes/bootstrap-openwrt-mvp/proposal.md). Archive after implementation and verification.

## Project status

The first OpenWrt release is in development preview. See the [OpenWrt build instructions](./docs/openwrt.md) for package formats and testing scope. Official iStoreOS support is pending hardware verification.
