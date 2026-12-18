# Sailvia · 帆路

**每条连接，走哪儿，为什么。**

Sailvia 是一个开发中的规则分流代理客户端。先做 OpenWrt，后续计划支持桌面和移动端。

当一台设备下载变慢，或者某个网站没走预期的出口，Sailvia 想回答三个问题：**命中了哪条规则？选中了哪个策略组？实际走了哪个节点？**

## OpenWrt 首版计划

- **导入订阅**：以 Mihomo 为首版内核，复用现有的 Clash/Mihomo 订阅与规则生态。
- **配置分流**：按域名、IP、GeoSite、GeoIP 或来源设备设置规则，支持调整优先级。
- **查看连接路径**：在 LuCI 里查看命中规则、策略组和实际出口，不必对着日志猜。
- **安全更新配置**：应用前校验，失败时恢复到上一份可用配置。

## 项目状态

目前处于规划阶段，尚无可下载安装的版本。OpenWrt 优先，桌面和移动端在后续规划中。

---

## English

**See where each connection goes, and why.**

Sailvia is a rule-based proxy client in development. It starts with OpenWrt, with desktop and mobile clients planned.

When traffic takes an unexpected path, Sailvia aims to show the rule that matched, the policy group it selected, and the outbound proxy actually used.

The initial OpenWrt release is planned around Mihomo and LuCI: import subscriptions, configure and reorder routing rules, inspect connection decisions, and roll back failed configuration updates.

**Status:** Planning stage. No installable builds yet.
