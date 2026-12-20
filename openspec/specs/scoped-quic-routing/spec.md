# scoped-quic-routing Specification

## Purpose
允许管理员只为已接管的指定 IPv4 来源启用 OpenAI QUIC 分流，同时为同端口的其他流量保留确定的直连路径，保留旧配置默认行为。

## Requirements

### Requirement: 可选的 OpenAI QUIC 分流

Sailvia SHALL 默认维持已有 UDP/443 旁路，且仅在用户确认应用并满足核心、接管范围及规则前提时，为指定 LAN 来源启用该例外。

#### Scenario: 为所选来源启用例外

- **WHEN** 管理员启用该选项并确认应用，且现有 OpenAI 规则可用于 QUIC
- **THEN** 从所选 IPv4 来源捕获新到达的 UDP/443，不改变其他来源、路由器本机、其他端口和 IPv6 的处理

#### Scenario: 识别或直连兜底

- **WHEN** 已捕获的 UDP/443 流量成功识别为满足启用 OpenAI 规则的 QUIC 主机名
- **THEN** 使用该规则的出口；其他主机名或无法识别的流量直连，不使用默认代理

#### Scenario: 原有配置或不满足前提

- **WHEN** 未启用选项，或启用但没有适用规则或核心能力
- **THEN** 原配置保持原旁路；缺少前提的启用请求在应用前被拒绝
