# fw3 / fw4 隔离捕获验收设计（尚未运行）

管理切片没有捕获接线。这里需要两种实验：先验证**管理操作不改变现有捕获**；未来接线后用同一拓扑验证**只有启用的精确记录改变捕获 DNS 的答案**。loopback 测试不等于任一实验。不得在真实路由器、NAS、宿主防火墙或生产 DNS 上执行本计划。

## 隔离前置条件

- 使用一次性 Linux VM/runner，分别带已有的 OpenWrt fw4 与 fw3/iStoreOS fixture rootfs、内核 TPROXY/conntrack 支持、对应的 nftables 或 legacy iptables 扩展、dnsmasq、Mihomo、rpcd、`dig` 和 `iproute2`。不要为本测试重试下载未通过校验的 SDK，也不要复用在用的 VM/路由器服务。容器中的 `iptables-nft` 不能冒充 fw3 验收。
- 无外部网卡/默认路由。使用嵌套的私有 mount、PID、network namespace，或等效一次性 VM。入口参考 `unshare --mount --propagation private --pid --fork --mount-proc --net`；**只在验证新 net/mount namespace inode 与父进程不同时**运行内部脚本。将 fixture 的 `/etc`、`/run`、`/tmp` 放在可写临时 rootfs，绝不 bind mount 宿主 `/etc`。没有所需的权限、内核或资产就退出，不回退到宿主 namespace。
- 在封闭 namespace 内创建 veth/桥：路由器容器 + 选中 IPv4 客户端 + 未选中客户端；第二条私有链路连接合成原 DNS、源站和代理出口。没有生产名称、账号、订阅或远端测速。独立采集子进程 PID、查询计数和长连接数据回包；测试完成销毁整套 namespace/rootfs。

## 验收矩阵

1. **基线（两后端）**：在 fixture rootfs 启动系统 dnsmasq/DHCP/RA、rpcd 和 Sailvia；用本地源站与代理验证捕获前后。检查未选客户端原样。记录选中客户端对合成 A/AAAA/SVCB/HTTPS 的 UDP/TCP 回包，持续并发查询未托管名称；建立一条持续回显的长代理连接。采集 Mihomo / 系统 dnsmasq PID 和 `/proc` 启动时间、Sailvia 捕获规则与策略路由快照（忽略计数器）、系统配置哈希、节点选择。对 root daemon 透过 `/proc/<pid>/status` 检查自有 dnsmasq UID/GID 不为 0，对 LISTEN inode 验证只绑定 `127.0.0.1` TCP/UDP，不在 IPv6、WAN 或 53 上侦听。
2. **当前管理切片**：未授权、只读、已有写权限三组 rpcd 会话实际调用，前两者不得读取记录或修改，不能用 mock 代替；已授权的查询只确认独立诊断。创建、更新、删除、停用记录及模块；在两个客户端重复 `dig @<fixture-dns> <name> A` 和 `dig +tcp ...`（NODATA 同时查 A 以外各类型）。启用的私有记录只在授权探测可见，**被捕获和未捕获客户端的 DNS 路径均保持基线**。两端原 DHCP 续租与 RA 保持正常；比较上述快照、Mihomo PID/启动时间、已有代理连接、未托管流量和合成上游命中数。
3. **异常与恢复**：分别占用备用 TCP/UDP 高端口，制造无法读的快照、运行进程退出/挂起，确认修订未前移及旧配置保留；带已保存启用状态重启 daemon 验证自动重放。显式停止 daemon，再用 `SIGKILL` 单独模拟异常退出，核对自有 dnsmasq 消失、端口释放，**不得**给系统 dnsmasq 发信号。验证只读/未授权错误与日志不泄漏名称或路径。不能只用正常停止验证 Linux parent-death 行为。
4. **将来的捕获阶段**：仅在单独 opt-in 连接新 ingress 后重复矩阵。预热原上游的同名 A/AAAA/SVCB/HTTPS 和子/兄弟域，查看双协议同名 A 原子更新、非 A NODATA，无托管名字漏到上游。删/停用恢复原路径，外部缓存 TTL 不伪装为已经清除。正常 CRUD 不替换 capture、清理所有 conntrack、重启 Mihomo 或更改节点。接线开关/紧急停用还要验证存量 DNS conntrack、安全防回环、fw3/fw4 guard 回滚。测试 IPv6 不在已支持捕获范围。

## 本地运行状态

预检在 Darwin/x86_64 明确停住：没有可执行的 Linux namespace/VM 工具和可用的专用 OpenWrt rootfs。没有迁用任何现有私有 VM 或连接另一台机器。本机只能运行 Go/JS 与独立 loopback 进程。另有 SDK-free 的 stock OpenWrt x86_64 Linux CI fixture（见 [verification.md](verification.md)），从真实 uhttpd 验证 ACL 与 daemon 异常退出，结果单独记录；它不接线 LAN 捕获。**真实 fw3/fw4/E20C 捕获、设备安装和 DHCP/RA 数据面仍待验**。
