## Why

iStoreOS 22.03.7 的软件源仍提供 2024 年版 GeoIP 和 GeoSite，刷新软件包索引也不会获得新版。用户需要像 PassWall 2 一样为两种数据分别指定更新 URL，而不必更换固件的软件源或手动覆盖系统软件包的文件。

## What Changes

- 在「设置与诊断 → Geo 数据」提供 GeoIP 和 GeoSite 独立的来源配置：保留现有数据、选择预设或填写公开 HTTPS URL。
- 可以选择一项或两项手动下载；隔离校验通过后展示待应用版本，用户确认才切换。每种数据保留上一版并支持独立回滚。
- 保留旧配置的数据来源及现有接管状态，下载、应用或回滚不写系统 Geo 文件，不改节点、规则、DNS 配置或接管范围。
- 首版不做定时更新、任意目录、私有下载地址、外部规则订阅或自动切换。

## Capabilities

### New Capabilities

- `geo-data-management`：配置、手动更新、校验、应用和回滚 Sailvia 使用的 GeoIP / GeoSite 数据。

### Modified Capabilities

无。

## Impact

涉及 Sailvia 后台、LuCI 设置页、写权限、私有数据目录和 Geo 文件加载。沿用当前 Mihomo 及应用前校验，兼容现有系统数据和本地文件模式；不改变 OpenWrt 软件源。
