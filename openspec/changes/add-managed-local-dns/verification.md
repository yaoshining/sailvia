# 隔离验证计划

所有文件位于临时目录，所有进程只监听 loopback 高端口，无真实 router、NAS、生产 DNS、账户或捕获改动。

| 场景 | 证据 / 通过条件 |
| --- | --- |
| 默认关闭、正常 CRUD | 空状态不起进程、不写快照；创建/修改地址、加域、停用及删除时经 TCP/UDP 查询；启用、停用及重放前后结果 |
| 精确边界、缓存污染 | 大小写、兄弟、父/子域，真实合成上游返回公网样式 A/AAAA/HTTPS/SVCB；命中的 AAAA/HTTPS/SVCB 均为空 NOERROR 且未进入上游；删后回归原上游 |
| 进程和事务失败 | 备用 TCP/UDP 端口占用、无效输入、进程早退、探针失败、提交中断、运行进程异常及重放；不发布未提交数据，不泄漏托管名 |
| 不重启核心 | 使用真实 pinned Mihomo、独立 fixture config；核对原 PID、相同长连接、并发未托管请求；不把测试进程等同 OpenWrt 捕获 |
| OpenWrt 设备与用户流程 | fw3/fw4 捕获 UDP/TCP、系统 DNS/DHCP/RA、状态持久化、权限、迁移、应急关停；没有隔离设备时明确阻塞 |

## 运行入口

给宿主机提供可信的 dnsmasq（已测 2.89）及对应平台的 Mihomo `v1.19.29` 可执行文件。使用绝对路径，不启用或停止系统服务：

```sh
cd apps/openwrt/sailvia/localdns
TEST_DNSMASQ=/absolute/path/to/dnsmasq \
TEST_MIHOMO=/absolute/path/to/mihomo \
  go test -race -count=1 -timeout=60s -v ./...
```

不提供变量时相应真实进程用例会明确跳过；没有跳过的默认关闭、输入、损坏状态及原子写入用例仍运行。GitHub `Local DNS fixtures` 工作流安装仅含二进制的 `dnsmasq-base`，校验包所用的 Mihomo SHA-256，再在只有 loopback 的 Linux 网络命名空间执行同一测试，不安装 Sailvia 包。

## 本阶段实测（iMac / Darwin amd64）

- 用 stock dnsmasq 2.89（带 DHCP/DHCPv6/TFTP 编译能力）与 GitHub 发布的 Mihomo `v1.19.29` 执行 `go test -race -count=2`，两轮所有用例通过。测试生成私有 DNS-only 配置且探测真实双协议 A；直查私有实例的子域无 A，派发层将兄弟、子域、父域交给真实合成上游。先预热上游 A/AAAA/SVCB/HTTPS，再启用托管，双协议同名 AAAA/SVCB/HTTPS 返回空答案；禁用/删除后恢复原路由。未向公网 DNS 发查询。
- TCP/UDP 端口冲突、语法/启动/探针失败、写入后 rename 前取消以及损坏快照均验证；已运行私有进程被终止或挂起只影响托管 A，未托管查询仍成功，且显式 `Replay` 可恢复。关闭并重新打开临时目录状态仍恢复同一已提交修订。没有测试掉电或 OpenWrt 重启。
- 真实 Mihomo 在同一个 PID 内保持一个已经建立的 HTTP CONNECT 代理会话，CRUD 及一次失败期间两轮分别记录 86 和 79 组成功的并行 DNS/连接探测；未托管名称经 Mihomo 到合成上游。样本是 loopback fixture，不代表 LAN 捕获。Linux/amd64 原后端测试二进制只交叉编译，未在 iMac 运行。
- **未宣称 Mihomo 支持此处需要的热更新。** 检查 pinned [`PUT /configs`](https://github.com/MetaCubeX/mihomo/blob/v1.19.29/hub/route/configs.go#L391-L438) 会进入 [`ApplyConfig`](https://github.com/MetaCubeX/mihomo/blob/v1.19.29/hub/executor/executor.go#L83-L122)，其中包含暂停隧道、配置代理/规则/监听器、更新 DNS、重置 resolver 连接等，不是专用 DNS 事务。没有向真实服务或 fixture 提交全量热重载；上面的证据来自不调用任何 Mihomo 控制 API 的替代路径。

## 停用与仍需验证

此 Draft 无路由器入口、安装或迁移步骤。fixture 中提交 `Enabled=false` 保留记录但恢复原 DNS 路径、停止专有实例；进程关闭与启用快照持久化是分开的。验证入口是 `TestRealDNSMasqExactCRUDAndReopen`，不应对现网执行。最终产品仍须实测 fw3/fw4 与 E20C 的双协议 LAN 捕获、原 dnsmasq/DHCP/RA 不变、节点 DNS 与旧继承策略无冲突、单独开关及故障应急停用、引导重放、权限、迁移和导入导出；不宣称 IPv6 捕获。没有使用私有 trial、真实路由器、NAS 或生产服务。
