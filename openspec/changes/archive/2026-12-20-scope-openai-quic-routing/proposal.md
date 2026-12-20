## Why

已有配置可让 TCP 命中 OpenAI 分流，但全端口 UDP/443 旁路使 Mihomo 看不到浏览器的 QUIC 请求。需要可选择在已接管的 IPv4 来源上识别这部分流量，而不把其他 UDP/443 改成代理。

## What Changes

- 增加默认关闭的「OpenAI QUIC 分流」；仅覆盖所选 IPv4 来源已旁路的 UDP/443。
- 仅匹配成功识别的 OpenAI 主机名；沿用现有启用规则的代理出口，其他同端口流量仍直连。
- 不改变路由器本机、其他来源、IPv6、其他端口或默认策略。不承诺账号授权结果。

## Capabilities

### New Capabilities

- `scoped-quic-routing`：在有限接管范围内识别 UDP/443 并保留直连兜底。

### Modified Capabilities

无。

## Impact

影响 Sailvia 规则编译、fw3/fw4 接管、LuCI 草稿与应用确认；不更改端口锁或核心补丁。
