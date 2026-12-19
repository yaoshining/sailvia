<h1 align="center">
  <img src="./assets/logo-zh.svg" alt="Sailvia · 帆路" width="192">
</h1>

<p align="center"><strong>每条连接，走哪儿，为什么。</strong></p>
<p align="center">简体中文 · <a href="./README.en.md">English</a></p>

Sailvia（帆路）是一个开发中的规则分流代理客户端。先做 OpenWrt，后续计划支持桌面和移动端。

当一台设备下载变慢，或者某个网站没走预期的出口，Sailvia 想回答三个问题：**命中了哪条规则？选中了哪个策略组？实际走了哪个节点？**

## OpenWrt 首版计划

- **导入订阅**：以 Mihomo 为首版内核，复用现有的 Clash/Mihomo 订阅与规则生态。
- **配置分流**：按域名、IP、GeoSite、GeoIP 或来源设备设置规则，支持调整优先级。
- **查看连接路径**：在 LuCI 里查看命中规则、策略组和实际出口，不必对着日志猜。
- **安全更新配置**：应用前校验，失败时恢复到上一份可用配置。

## 项目结构

```text
apps/
  openwrt/
    luci-app-sailvia/   LuCI 管理界面
    sailvia/            路由器端服务与 Mihomo 配置管理
  desktop/              桌面端（预留）
    macos/              macOS
    windows/            Windows
  mobile/               移动端（预留）
    ios/                iOS
    android/            Android
    harmonyos/          HarmonyOS（鸿蒙）
shared/
  schemas/              跨端数据结构定义
  fixtures/             各端共用的测试样例
assets/                 Logo 等品牌资源
docs/                   设计与开发文档
scripts/                仓库通用脚本
```

首版的软件包分工见 [OpenWrt 目录约定](./docs/openwrt.md)。

## 项目规格

功能、设计、任务和验收统一用 [OpenSpec](./openspec/config.yaml) 管理。当前提案：[OpenWrt 首版](./openspec/changes/bootstrap-openwrt-mvp/proposal.md)。实现和验收完成后再归档。

## 项目状态

OpenWrt 首版进入开发预览。双格式构建及试用范围见 [OpenWrt 开发说明](./docs/openwrt.md)。iStoreOS 真机验收完成后再标记正式支持。桌面和移动端在后续规划中。
