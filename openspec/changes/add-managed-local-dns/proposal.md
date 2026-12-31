## Why

系统 dnsmasq 记录更新和接管客户端的 DNS 分流规则目前没有一起刷新。重新应用整个 Sailvia 配置会干扰不相关代理连接。GitHub #5 提议把本地记录管理与系统 DNS/DHCP、核心和流量规则解耦。

## What Changes

- 增加默认关闭的独立 Local DNS Management：Sailvia 维护精确 FQDN 的 IPv4 记录，并使用自己管理的 DNS-only dnsmasq。
- 普通增、改、停用、删只更新本地记录与 DNS 查询路径，不通过完整核心应用。未命中域名保留现有解析路径，命中域名不向外部解析器泄漏。
- **本 Draft 阶段**只交付未接入已安装服务的基础模块与隔离实验：记录快照、独立进程、精确派发、失败保留及重打开。该 PR 不暴露开关。叠加管理切片允许授权管理员在既有设置页管理、探测独立解析器；仍不接入客户端捕获。
- 非目标：修改系统 dnsmasq、DHCP、RA、WAN 监听、代理节点、订阅或扩大接管范围；不依赖 #4/#6，也不读取私有 trial 配置。

## Capabilities

### New Capabilities

- `managed-local-dns`: 不干扰核心的可选、独立本地 IPv4 域名解析。

## Impact

后续接线会影响启用时捕获 DNS 的内部归属、预留端口、LuCI/RPC 以及服务生命周期。基础阶段不改变产品运行路径、系统服务或产品配置。
