## 1. 隔离基础

- [x] 1.1 从独立 `origin/main` 基线写 OpenSpec 和验证计划。
- [x] 1.2 实现受限记录快照、DNS-only 进程及 TCP/UDP 代际预检。
- [x] 1.3 实现精确查询派发、默认关闭、事务保留和重放。
- [x] 1.4 在 host fixture 验证真实 dnsmasq、失败路径和 pinned Mihomo 对照；加入轻量测试入口。

## 2. 守护进程管理切片（仅独立解析，不接线接管 DNS）

- [x] 2.1 接入守护进程启动、停止、独立状态、故障重试与单独停用；保持默认关闭、preview 锁定和高端口 loopback-only。
- [x] 2.2 经现有写 ACL 加入 CRUD、精确诊断及无副作用导入预览；在既有设置页加编辑器。旧权限及非 DNS 接口不变。
- [x] 2.3 验证宿主机生命周期、ACL 声明和管理 UI 语义，提供 Linux 隔离捕获验收方案；真实 OpenWrt ACL 和捕获仍待验证。

## 3. 后续捕获接线和产品验收

- [x] 3.1 实现默认不接线的稳定 DNS 入口，复用 fw3/fw4 规则；加入防回环及与核心设置的双向事务冲突检查。
- [x] 3.2 加入 SDK-free Linux 两网络命名空间 + veth 集成用例：实际 LAN 53 与 TPROXY 流量、iptables-legacy/nft 与 Mihomo，核对 TCP/UDP、持续连接、独立上游、规则指纹、故障和停用。
- [ ] 3.3 在真实 Linux CI 核实两套内核规则用例结果；区分内核规则 fixture、OpenWrt 防火墙管理器和实体设备证据。
- [ ] 3.4 待单独授权的硬件验收：实际 fw3/fw4/E20C、live DHCP/RA、整机重启及 IPK/APK 安装，之后再考虑产品启用。
