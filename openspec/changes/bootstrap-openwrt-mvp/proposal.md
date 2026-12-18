## Why

OpenWrt 用户能设置分流，却往往要翻日志才能知道某个设备的连接为何走了某个出口。Sailvia 首版要让用户从导入订阅到查看实际分流结果，在 LuCI 内完成一次闭环。

## What Changes

在「服务 → Sailvia」下提供五个页签：概览、订阅与节点、分流规则、实时连接、设置与诊断。保留 iStoreOS 原有外壳，只定制 Sailvia 页面，不改其他插件。

首版不做桌面或手机客户端、第二种代理内核、完整 Clash YAML 编辑器、长期连接历史或云同步；不承诺与其他透明代理服务同时接管同一批流量。

## Capabilities

### New Capabilities

- `openwrt-dashboard`: 服务状态、开关、配置状态和诊断。
- `subscription-management`: 导入与刷新一条 Clash 兼容订阅，查看节点并手动选择策略组出口。
- `routing-policy`: 设置按设备、域名、网段、GeoSite 或 GeoIP 匹配的有序规则与默认出口。
- `connection-inspection`: 从运行时读取实时连接，解释规则、策略组和实际出口。
- `safe-router-apply`: 限定接管设备、校验、应用、回滚及恢复原网络状态。

### Modified Capabilities

无。

## Impact

新增 `luci-app-sailvia` 和 `sailvia` 两个软件包；不修改全局 LuCI 主题、既有代理插件或其他设备设置。仅发布通过实机验收的架构和固件组合。
