# E20C 真机验收（家庭网络地址及设备身份已脱敏）

- iStoreOS E20C / fw3，Sailvia 后台与 LuCI 均为 `0.1.0~trial1-14`。保留 `v1.19.29-sailvia.4` 核心及既有配置，应用私网设置后配置为 v54。
- 通过 HDC 确认测试电视（HarmonyOS API 24）发出 ping。iStoreOS 的 `br-lan` 抓包显示来源为下级路由器的 IPv4，确认该路径经过华为路由器 NAT，无需新增电视子网的回程路由。
- Sailvia 自动发现 6 个 tailnet 设备；仅为经确认的下级路由器 IPv4 /32 放行到这 6 个地址的转发。不放开 Tailscale 接口到路由器的新入站或到 LAN 的反向访问；Tailscale 不接管 DNS、未发布本地子网、未启用 Exit Node。放行规则已保存到 fw3 配置，并在运行中生效；未全局重载防火墙。
- 测试电视 ping 两台已在线 tailnet 设备均收到回包。`tailscale0` 抓包核对其中一台目标的请求和响应，远端所见来源为 iStoreOS 的 Tailscale 地址。测试电视对 iStoreOS 网关及公网探针的 ping 均正常，路由器默认出口未变。
- 真机未中断隧道或全局重载防火墙，未使用电视上的应用验证某项服务。掉线阻断、撤销与无 NAT 子网识别见此前的隔离 Linux 测试；不能把这些结果当成真机的中断或撤销验收。

## 首轮交接复核（未连接真机）

| 检查 | 本次结果 |
| --- | --- |
| `node --test scripts/openwrt-private-preview.test.cjs`（Node v24.18.0） | 1/1 通过。在 VM 中加载实际 LuCI 确认和 RPC 声明，检查不同预览各回传自己的标识、普通应用不需要标识；执行 rpcd `list` 核对 `apply` 参数。不是浏览器或真实 rpcd 服务验收。 |
| `node --check` | 9/9 通过：7 个 LuCI JS、2 个 OpenWrt CJS。 |
| `/bin/bash -n` | 7/7 通过：init/rpcd 脚本及 5 个 OpenWrt shell 脚本。仅语法检查。 |
| Go / Linux netns / fw3 / 真机 | 未跑。macOS worker 无 Go、Linux netns 或容器运行时；未启动 Sailvia、没有触碰任何路由器或服务。迁入记录保留；本次未重新独立比对 Git 基线。 |

## 第二轮：入口隔离及 fw3 丢链修复（未连接真机）

- 已写源码和回归用例；当前 macOS worker 无 Go、`ip`、iptables-legacy 或 Linux 命名空间，**未运行 Go 构建、Go fixture、实包或真正 fw3 重载**。Node 契约测试 1/1、JavaScript 语法检查 9/9、shell 语法检查 7/7；不把它们当成内核验收。
- 隔离依据：`raw/PREROUTING` 的资格仅取决于确认的入接口、源和目的，按包设置 `fwmark`，同时按连接的原方向设置独立区。其他入接口或本机没有这两个条件；不新增 `ACCEPT` 或面向其他源/目的的路由。如果已有系统规则本来就把其他入口路由到 Tailscale，Sailvia 不拦截它，也不给它自己的 SNAT。无标记的 102 是最后一道阻断，不依赖私网链。

### 独立复核（Linux runner，未接触真机）

- 2027-01-01：以精确迁移源码复验，Linux amd64 Go 1.27.5，`go test -race -v -run '^TestPrivateTunnel' ./...` 9 个顶层测试成功，2 个内核测试按预期跳过。9 个补链 fixture 子用例成功。
- 全套 `go test -race -v ./...`：44 个顶层通过、1 个既有 Unix socket 用例 `TestSelectionLostResponse` 因沙箱不允许本地 socket 失败、5 个跳过（未宣称全套通过）。
- 隔离命名空间尝试在 `ip` 打开 netlink 时被环境权限拒绝，未执行内核测试，iptables-legacy 不可用。需在支持这些能力的独立 CI runner 验证，仍不具备真实 E20C/fw3 分表重载验收证据。
- LuCI 预览契约 1/1，OpenSpec 严格校验通过。上述仅为源码/fixture 验证，不视为真机或发布验收。

### 在隔离 Linux 独立复跑

从仓库根目录执行。使用 Go ≥ 1.24，Linux `iproute2`、`unshare`/`nsenter`、iptables-legacy（含 save/restore），以及 Python ≥ 3.10。以下 `sudo unshare -n` 各创建独立的空命名空间；只在可丢弃的 Linux runner/VM 执行，不在真实路由器或宿主网络命名空间运行内核测试。选择 legacy 命令只通过临时 `PATH`，不修改系统 alternatives：

```sh
set -eu
node --test scripts/openwrt-private-preview.test.cjs
cd apps/openwrt/sailvia/src
unset SAILVIA_TEST_PRIVATE_NETNS
go test -race -v ./...
probe=$(mktemp -d)
trap 'rm -rf "$probe"' EXIT
go test -c -o "$probe/sailvia-private.test"
sudo unshare -n sh -ec '
  sysctl -w net.ipv4.ip_forward=1
  SAILVIA_TEST_PRIVATE_NETNS=1 exec "$1" -test.v -test.run "^TestPrivateTunnelKernelPolicy$"
' sh "$probe/sailvia-private.test"
mkdir "$probe/legacy"
for suffix in '' -save -restore; do
  tool=$(command -v "iptables-legacy$suffix")
  ln -s "$tool" "$probe/legacy/iptables$suffix"
done
sudo unshare -n sh -ec '
  export PATH="$2:$PATH"
  SAILVIA_TEST_PRIVATE_NETNS=1 exec "$1" -test.v -test.run "^TestPrivateTunnelKernelFirewall$"
' sh "$probe/sailvia-private.test" "$probe/legacy"
```

| 用例 | 断言（待独立复跑） |
| --- | --- |
| `TestPrivateTunnelRepairFixture` / `RecoveryAdmission` / `ReloadDigest` | 只补建完全缺失的链；测试全部新增后才实际提交；已有空链、变更、移位、外部引用或同名链不改。失败或二次丢链不开放查表；仅计数器或时间改变不触发恢复。 |
| `TestPrivateTunnelReservedResources` / `LegacyRules` / `PolicyOwnership` | 拒绝外部占用保留标记、区域、相关 RPDB 掩码或流量卸载；校验 raw 分类、SNAT 的原方向和出口匹配、旧版 101 的精确识别、不收养不明规则。 |
| `TestPrivateTunnelKernelPolicy` | 对真实 `ip` 验证未启用或无标记时不可达；旧 101 先切断、新 101 幂等；NAT 和下级网源的查表有效；撤回 `/10` 后不使用 `/9` 或默认出口；撤销保留无关 RPDB。此用例不发包。 |
| `TestPrivateTunnelKernelFirewall` | veth 上发 UDP 并回显：选中直连和路由源看到 SNAT 且收到回包；另一入口以相同五元组复用其既有路由但没有 Sailvia SNAT，未选 LAN 源仍走原 WAN；注入错误表 52 出口被保护链阻断；模拟清除所有自有链后、监控介入前也不落 WAN，补链后仍须先验证再开 101；仅清 SNAT 也能补建；撤路仍阻断，撤销仅恢复原策略。未调用真正的 `fw3 reload`。 |

仍须在**可丢弃的实际 E20C/fw3 镜像**验证发行包的 `raw` 表、`MARK` 和 `CT --zone-orig` 扩展确实可安装，验证应用 TCP/UDP 和回包，并做一次真正的 fw3 重载。这是镜像兼容和分表重载顺序的门槛，不能用 Ubuntu 内核或“只删自有链”的模拟代替。验证时记录入口/保护/NAT、101/102 和 WAN 观测；全程不允许修改其他链来让检查通过。

### 已知限制与剩余风险

- 若只丢 SNAT 或出接口保护、raw 分类仍在，在监控识别并关闭 101 前，不能证明私网流量瞬时全停：表 52 有效时可能继续经 `tailscale0`，例如新流量未做 SNAT。正常表 52 路由撤回、或分类链丢失时，已有 102 阻断默认出口。若要求对任意分表摘除和并发路由写入也实现瞬时全停，fw3/RPDB 没有跨表事务；须另审可独立于重载保留、且能在 SNAT 后检查的出口机制，不能凭监控轮询宣称实现。
- 匹配维度是逻辑入接口加源/目标 IPv4，不识别同一 LAN 内冒用同一地址的物理设备，也不区分同一 NAT 后的设备；尾端回包仍由既有转发策略决定。保留标记和区域不得通过未检查的 tc/BPF 或其他外部规则重用；表 52 和 RPDB 不可有其他同时写入，禁止旁路卸载。
- 重启／内部回滚使用已确认快照。升级会关闭旧版无标记 101；不会清除全局 conntrack。旧版在默认区已经建立的 NAT 不会被追溯迁移，升级验收前用新五元组并等旧流自然结束。系统早期启动、并发外部改写和无法确认所有权的异常不能承诺自动修复。
- LuCI 与后台须同版。旧 UI 不会回传新标识，此时私网应用应被后台拒绝，既有生效配置不因该拒绝而切换。

## 维护窗口：最小可逆验收（待授权，由维护者执行）

前提：Dot 完成隔离验证；在同一版本的 LuCI / 后台上操作；已确认 fw3 区域约束、表 52 无外部写入，有独立的本地恢复通道。仅用一台电视、一个已批准的 tailnet IPv4 和该设备**已有**的应用端口。预先约定每步允许中断时长和恢复人，上一步恢复后再做下一步。不改登录、ACL、路由配置、DNS、Exit Node，不影响其他节点。若 Tailscale 进程中断会影响窗口外业务，则不执行这一项，也不记为通过。

1. **基线及应用层**：记录版本、Sailvia 修订号、已确认范围、LAN 上实际观察到的来源（NAT 时为下级路由器）、默认路由、`ip -4 rule show`、表 52 和 `iptables-save` 中 Sailvia 链及必要的现有转发策略（只留脱敏证据）。电视通过目标 IPv4 在实际应用拿到期望响应；核对 `tailscale0`、远端看到 iStoreOS 的 Tailscale 地址；同时测网关、公网和一台未选设备的原路径。若应用基线未通过，不进行故障注入。
2. **隧道短时中断**：维护者按已审核的本地服务操作短时中断本机 Tailscale 并立即备好恢复；不注销或写登录设置。确认表 52 中目标已没有符合条件的路由、101/102 仍在、普通默认路由未变。用电视发有限次数的新连接，同时在实际 WAN 出接口按目标 IPv4 观察；应连接失败且无明文目标包，网关及公网探针仍正常。只有接口不可用但路由未撤回，不算覆盖撤路分支。恢复 Tailscale 后确认路由、原应用和对照探针全部恢复。
3. **单次 fw3 重载**：从本地恢复通道发起；记录重载前、重载后及监控处理后的链、规则、Sailvia 状态和目标流量。若自有链完全缺失但预检与所有权仍成立，预期保留 102、关闭 101、补建三链并验证后才重新启用带标记的 101。代理链丢失则代理停止，不自动重开；所有权不明或自有链内容/挂接改变时不应自动覆盖。核对 WAN 无目标包。失败时停止探针，通过本地通道核对防火墙后恢复基线，不手工清空全局规则。
4. **显式撤销及恢复**：优先只关闭「Tailscale 私网」并应用，保留其余接管和 DNS 设置。确认 `SVL_PRIVATE_IN`、`SVL_PRIVATE`、`SVL_PRIVATE_NAT` 和 Sailvia 私网 101/102 消失，旧规则及表 52、默认路由不变，普通代理和对照探针正常。目标按原策略路由（用 `ip -4 route get <目标> from <已观察来源> iif <LAN>` 核对，不主动把目标探针送上 WAN）。按基线的启用状态恢复；若原先启用，重新预览同一范围并应用，再复验第 1 步。修订号正常递增，不回写旧状态文件。

**立即停止**：WAN 出现目标包、出现新反向访问、路由/防火墙与预期不符、管理连通性丢失、未选设备受影响，或超出预定中断时长。停止探针，先恢复被短时中断的本地组件，再通过本地通道恢复已知配置；若不确定私网是否会落入 WAN，保留终止规则并停止后续操作，不清全局规则、不临时放宽防火墙。记录前后状态、偏差和恢复结果，未达项保持未勾选。

### 独立 Linux CI 实包夹具复验

PR #6 首轮 E20C CI 的打包、fw3 编译、Go fixture、LuCI 和实际隔离 RPDB 检查均通过。实包测试有四项未 SNAT 的正向接收断言失败，不能据此确认负向阻断。接收命名空间缺少 LAN 源网段反向 FIB 路径；这个缺口符合反向路径检查丢包的表现，但旧 CI 未记录接收侧计数，具体丢包点仍未证实。

仅调整测试夹具：保留接收端 rp_filter，添加两个接收端反向路径；安装 Sailvia 规则之前要求 guest → tail、LAN → WAN 的未 SNAT 实包正对照实际接收；同步两端绑定、区分迟到报文，失败打印 FIB、链路、邻居和规则计数。原有安全断言不变，生产代码无修改。Go Linux amd64 测试二进制交叉编译通过；修正后的实包结果等待 CI。
