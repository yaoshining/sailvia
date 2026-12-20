# legacy-router-capture Specification

## Purpose
为使用 firewall3 的 OpenWrt／iStoreOS 路由器提供可明确启停的单 IPv4 流量接管，在接管冲突或应用失败时保护原有网络和 LuCI 管理访问。

## Requirements

### Requirement: 单设备 fw3 分流
fw3 试用构建 SHALL 使用传统 iptables 后端，在明确应用后接管所选 LAN IPv4 的适用流量，保持 LuCI 及未选设备原有路径。默认不接管路由器本机。

#### Scenario: 选择测试设备
- **WHEN** 在可用的 fw3 上仅启用一台设备
- **THEN** 核对该设备的 TCP、UDP、DNS 和实际出口，其他设备不被接管，内部端口不对外开放

### Requirement: 独立确认路由器本机分流
系统 SHALL 在明确勾选并应用后才捕获路由器发起的适用 IPv4 TCP/UDP。排除核心出站、LAN、管理目的、本机 DNS 和入站连接回包。

#### Scenario: 启停本机分流
- **WHEN** 配置明确包含本机接管范围，随后停用或发现本机链变动
- **THEN** 只在正常运行时处理符合范围的连接；撤销自有输出、回环接管与策略路由，保留管理通道和未选设备路径

### Requirement: 冲突和恢复
系统 SHALL 在其他代理、流量卸载、同名链、路由冲突及依赖缺失时拒绝接管，不修改系统防火墙配置。

#### Scenario: 保留已有服务
- **WHEN** 存在 PassWall 2 接管或其他服务同名链
- **THEN** 不停止现有服务、不清空已有链，报告冲突

#### Scenario: 部分提交失败
- **WHEN** 应用失败或清理中断
- **THEN** 恢复先前有效配置或退出接管，清理只影响自有资源，失败可重试
