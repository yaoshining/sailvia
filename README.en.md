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

## Project status

Sailvia is in the planning stage. No installable builds are available yet.
