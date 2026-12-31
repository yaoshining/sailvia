# 第三阶段 · 隔离捕获实现与验收

以 #8 精确 `2bcaf8bdf0b69d9a682099c8cd0642a333f3b8b4` 为父提交；保留 #7、#8 和现有默认行为。此阶段只面向授权的隔离验证，不是设备发布或硬件操作指令。

## 两个独立开关

- 后台只在启动时读取 `/etc/sailvia/local-dns-capture`：不存在是 #8 原路径；存在时必须是私有状态目录内的 0600 空普通文件（不接受符号链接）。这是维护窗口的接线选项，不由 LuCI 热切换。迁移已有运行实例需要一次正常维护启动，**不能保证那次旧连接不断**。不改防火墙规则、系统 dnsmasq、DHCP、RA 或代理节点。
- 接线就绪后，既有认证 + Sailvia 写权限控制独立记录开关与 CRUD。正常写入和停用不重新绑定捕获端口、改规则、重启或 reload Mihomo。停用记录会即时恢复原 DNS 解析（已进入旧代的查询仍可能完成），保留快照；退出试验接线则在维护窗口移除启动标记并正常启动原路径。若接线预检或监听失败，不开启不完整接管；清理沿用现有所有权/回滚，不删除 DNS 记录。

## 解析边界

`已选 LAN IPv4 来源:任意端口 → 原目标 UDP/TCP :53 → 现有 REDIRECT :17892 → Sailvia 派发`。入口只绑定具有单一、可确认 IPv4 的 LAN 端口地址，沿用已有 DNAT/connmark INPUT 保护，并检查客户端源 IPv4。托管的精确 FQDN A 走专用 loopback dnsmasq；AAAA、HTTPS、SVCB 为 NOERROR 空答；私有进程故障时托管 A 为 SERVFAIL，不查询原路径。未托管的标准 DNS 查询（含兄弟/父/子域）同协议转给原 Mihomo DNS，只把其监听位置改为 `127.0.0.1:17893`。业务 nameserver-policy、远端 DoH 出口、节点独立 DNS 以及原静态配置不被重写；已有 DNS 客户端缓存无法远程清除。此阶段不支持多问题 DNS 报文或把原客户端 IP 透传给 Mihomo，不新增 IPv6、DoH 或 DoT 捕获。若 LAN 地址、接口或选择设备变动，需要遵循既有接管配置的应用流程。

## 运行与证据边界

`.github/workflows/local-dns-fixtures.yml` 的 `Captured LAN DNS` 矩阵运行 `scripts/openwrt-localdns-capture-fixture.sh`。脚本不会在缺少独立网络、挂载和 PID namespace 的情况下执行；路由器侧无默认路由；真实客户端在另一个网络 namespace，经 veth 将查询发往 `192.0.2.53:53`，从不把 DNS 指向实验解析端口。内核使用原 Sailvia 生成的 iptables-legacy/nft 与策略路由规则，真实 pinned Mihomo、专用 dnsmasq、独立合成业务 DNS、节点解析器、端口 53 系统 DNS 替身及代理回显均在内。无 SDK；测试程序不运行设备的 ubus/防火墙管理器、真实 DHCP/RA 或包安装。认证仍由另一条原生 OpenWrt rootfs fixture 验证。

用例断言双协议、非精确名称、预热后的 HTTPS/SVCB NODATA、托管 AAAA NODATA、故障 fail-closed 与重放、入口和工作端口冲突、revision 及保留名称冲突、启停删除、启动持久恢复；并用相同 Mihomo PID、单一已建立的真实 TPROXY 长连接、并发未托管 UDP/TCP 查询、规则/策略路由/Mihomo 配置比较，以及选中节点查询与单独节点 DNS 校验无关路径。CI 日志才算 Linux 数据面实测：Darwin 的 `go test -race ./...`、`go vet ./...`、LuCI/ACL contract 和 Linux 测试交叉编译不算该证据。无真实 iStoreOS/E20C/NAS/router、私有 trial 数据或生产 DNS 实验。不同硬件/内核/防火墙管理器，以及 live DHCP、RA 和整机重启，均需独立验收。
