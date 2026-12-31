# 隔离验证计划

早期 fixture 仅使用临时目录和 loopback；第三阶段仅在新的 Linux 网络、PID 与挂载命名空间中创建虚拟 LAN 及捕获规则，无真实 router、NAS、生产 DNS、账户或宿主机捕获改动。

| 场景 | 证据 / 通过条件 |
| --- | --- |
| 默认关闭、正常 CRUD | 空状态不起进程、不写快照；创建/修改地址、加域、停用及删除时经 TCP/UDP 查询；启用、停用及重放前后结果 |
| 精确边界、缓存污染 | 大小写、兄弟、父/子域，真实合成上游返回公网样式 A/AAAA/HTTPS/SVCB；命中的 AAAA/HTTPS/SVCB 均为空 NOERROR 且未进入上游；删后回归原上游 |
| 进程和事务失败 | 备用 TCP/UDP 端口占用、无效输入、进程早退、探针失败、提交中断、运行进程异常及重放；不发布未提交数据，不泄漏托管名 |
| 不重启核心 | 使用真实 pinned Mihomo、独立 fixture config；核对原 PID、相同长连接、并发未托管请求；不把测试进程等同 OpenWrt 捕获 |
| OpenWrt 设备与用户流程 | fw3/fw4 捕获 UDP/TCP、系统 DNS/DHCP/RA、状态持久化、权限、迁移、应急关停；没有隔离设备时明确阻塞 |

## 运行入口

以下是 #7 的独立工作树入口；叠加切片移动到 `src/internal/localdns`，请见下文相应命令。给宿主机提供可信的 dnsmasq（已测 2.89）及对应平台的 Mihomo `v1.19.29` 可执行文件。使用绝对路径，不启用或停止系统服务：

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

#7 无路由器入口、安装或迁移步骤。fixture 中提交 `Enabled=false` 保留记录但恢复原 DNS 路径、停止专有实例；进程关闭与启用快照持久化是分开的。验证入口是 `TestRealDNSMasqExactCRUDAndReopen`，不应对现网执行。没有使用私有 trial、真实路由器、NAS 或生产服务。

## 叠加管理切片（基于 #7 `70c7947562e7d486c1e3cee866b929617e80ef47`）

仅在临时状态目录、随机 loopback 高端口运行现有与新增 Go 用例，普通后端回归不启动原捕获工具：

```sh
cd apps/openwrt/sailvia/src
TEST_DNSMASQ=/absolute/path/to/dnsmasq go test -race -count=1 -timeout=60s ./...
TEST_DNSMASQ=/absolute/path/to/dnsmasq TEST_MIHOMO=/absolute/path/to/mihomo \
  go test -race -count=1 -timeout=60s -v -run '^TestMihomoKeepsPIDAndTunnelAcrossCRUD$' ./internal/localdns
go vet ./...
cd ../../../..
node --test scripts/openwrt-localdns-ui-test.cjs
```

- Darwin/x86_64：完整 Go 宿主机回归及 `go vet` 通过。RPC fixture 联通真实 dnsmasq 2.89，验证空状态无进程/文件、授权后的 RPC 请求格式、真实 TCP/UDP A、exact REFUSED、AAAA/HTTPS/SVCB NODATA、修订隔离、损坏状态保留、备用端口占用/失败重放、自动恢复、单独停用与退出。普通 `status` 内容与主 revision 无变化。
- 真实 Mihomo v1.19.29 的独立 fixture 复验保持同一 PID/同一代理长连接，83 组并发 DNS/长连接探测成功；未进行全量配置热重载。这不是路由器的捕获证明。
- 3 项 Node 管理面 fixture（ACL 声明与 rpcd 注册、只读/锁定界面、迁移草稿与过期修订/独立停用）通过。不是 live rpcd 授权或真浏览器验收。`node --check`/`sh -n` 通过。Linux amd64 完整版、arm64 fw3 锁定版只用 Go 交叉编译成功，未构建/安装 IPK/APK；未下载 SDK。
- 授权界面中的应急按钮“停用解析器 · 保留已保存记录”是独立事务，停掉管理实例，不应用主配置。无捕获接线，不能用这个按钮或启用状态推断 LAN DNS 实际切换。迁移只能粘贴 `FQDN=IPv4` 或导出的 JSON；预览不提交，不读取自定义路径或系统 dnsmasq。
- [Linux 隔离捕获验收设计](capture-namespace.md) 已写，Darwin 预检无 Linux namespace 工具或专用 fixture VM，未运行。实际 fw3/fw4/E20C、live rpcd ACL、Linux root→nobody 及异常父退出、包安装和原 DNS/DHCP/RA 仍待验。设备端口兼容、快照掉电语义、当前设置后续变更的双向冲突、稳定 ingress 与防回环均为接线门槛。
- 叠加 Draft 仅以 #7 的公开分支为基线；不改 #7，不合并或发版。#7 的 loopback CI 不算作叠加切片的验证。

## Linux CI 验证入口（不用 SDK）

`Local DNS fixtures` 保留 Ubuntu 独立 loopback race 用例，并增设 `OpenWrt rootfs + authenticated local DNS`。后者编译 Linux daemon，使用固定摘要的官方 OpenWrt 24.10.6 x86_64 rootfs，直接放入临时二进制、项目 rpcd 插件和真实 ACL。测试只在 `--network none` 的 Docker 中运行，并校验独立 mount/net namespace、仅 `lo`、无默认路由；不安装 IPK，不接触任何设备。完整 SDK 包工作流用于以 `main` 为目标的 PR 和手动运行，不在叠加 PR 重复执行。

真实 `uhttpd` → `ubus` → `rpcd` 会话验证匿名和只读拒绝、写权限才可 CRUD；Linux root daemon 启动 `nobody` 子进程，SIGKILL 父进程后验证 worker 退出、新 daemon 仍可恢复已提交快照。比较独立系统 DNS fixture 进程/答案、DHCP/防火墙配置哈希、原节点、nft 与策略路由。没有模拟真实 DHCP 续租、RA 数据面、fw3/fw4 LAN 捕获或 E20C 安装。#8 精确提交 `2bcaf8bdf0b69d9a682099c8cd0642a333f3b8b4` 的 Linux CI run `53037384164` 中，loopback 与 OpenWrt rootfs/authenticated 两个 job 均成功。
