# OpenWrt 首版构建与验收

## 开发预览矩阵

| 固件环境 | 目标 | 包管理器 | 构建产物 | 核心 |
| --- | --- | --- | --- | --- |
| OpenWrt 24.10.6 官方 SDK | x86/64 | opkg | `sailvia`、`luci-app-sailvia`（.ipk） | Mihomo v1.19.29，amd64 v1 |
| OpenWrt 25.12.0 官方 SDK | x86/64 | apk | `sailvia`、`luci-app-sailvia`（.apk） | Mihomo v1.19.29，amd64 v1 |
| iStoreOS 22.03.7-2025051615 官方 E20C 镜像 | rockchip/rk35xx · aarch64_cortex-a53 | opkg | `sailvia`、`luci-app-sailvia`（.ipk 界面预览） | Mihomo v1.19.29，ARM64 |
| iStoreOS 22.03.7 实机（首次界面验收） | E20C · aarch64_cortex-a53 | opkg | 后台 `0.1.0~preview1-2`、LuCI `0.1.0~preview1-3` | 接管锁定，未启动核心 |
| iStoreOS 22.03.7 实机（[原生订阅和分流组验收](../archive/2026-12-20-support-fw3-passwall2-migration/verification.md)） | E20C · aarch64_cortex-a53 | opkg | 前后台均为 `0.1.0~preview1-5` | 接管锁定，草稿已保存，未切换流量 |

对应 SDK 与实测根文件系统均校验 SHA-256。矩阵选择 x86/64 建立两种打包的可重现基线。固件下载目录见 [OpenWrt 24.10.6](https://downloads.openwrt.org/releases/24.10.6/targets/x86/64/) 和 [OpenWrt 25.12.0](https://downloads.openwrt.org/releases/25.12.0/targets/x86/64/)。

## 云端验收

- 后台执行 Go race 测试，检查订阅隔离、规则优先级、非法规则、Geo 数据缺失、连接未知字段和故障回滚；使用固定 Mihomo 验证生成配置及 Geo 错误。
- 使用两代 SDK 分别生成各自格式的后台与 LuCI 包，保存校验清单。
- 在每代干净 OpenWrt 根文件系统使用原生包管理器安装和卸载，检查软件包数据库、Mihomo 版本、菜单及文件、rpcd 注册、默认停用状态和来宾权限。根文件系统测试使用隔离容器，不启动完整固件。
- 连接层只接受 Mihomo 的 TProxy 记录和当前选中设备的源 IPv4，未知出口保持未知。样本使用虚构地址。

## 已记录的云端结果

- 固定 SDK 各构建两件 0.1.0-r1 软件包，`SHA256SUMS` 校验通过。原生 opkg 和 apk 均在对应官方 x86/64 根文件系统中安装两件包并卸载，核对软件包记录、Mihomo v1.19.29、LuCI 页面、ACL、服务脚本的安装与移除。
- Go 竞态检查通过。无头 Chromium 使用虚构连接验证五页导航、窄屏连接详情、暂停、筛选与样式作用域。截图按 [Open Pencil 导出图](../../../docs/design/openwrt/) 对照；真实 iStoreOS 主题与 PassWall 2 仍待验收。
- 本地云端 chroot 允许原生包操作，限制独立创建 ubus Unix 套接字及 nftables Netlink。GitHub Actions 流程在隔离容器中额外检查 rpcd、默认停用状态和来宾权限。接管与回滚的实机数据面检查仍待完成。

## E20C 界面预览验收

- 基线为官方 E20C `22.03.7-2025051615` 根文件系统，镜像 SHA-256 为 `3da09ece95c7934c5b60fe3a16e2fdc8f7580f8fd23369c6d062bb5203cf5cdb`。厂商发布物提供 ImageBuilder 及清单。本项目用固定的 iStoreOS 22.03 `ipkg-build` 打包静态 ARM64 执行文件，因此无需套用上游 24.10/25.12 的 musl 或内核模块 ABI。 [官方发布元数据](https://fw.koolcenter.com/iStoreOS-22.03/e20c/version.latest) · [rk35xx 清单](https://fw.koolcenter.com/iStoreOS-22.03/ib/rk35xx/istoreos-rockchip-rk35xx.manifest)
- 镜像与目标 E20C 的只读记录匹配 `aarch64_cortex-a53`、LuCI `git-24.339.46321-5f9267c`、rpcd `2022-12-15-7de4820c-2`、fw3 `2022-02-17-4cd7d4f3-5` 和 Linux `5.10.221`。目标设备的完整固件构建日期以现场记录为准。
- 原生 opkg 离线安装与卸载在官方 ARM64 根文件系统中经 QEMU 用户态运行。测试检查包数据库、LuCI 菜单和 ACL、Mihomo 版本、rpcd 状态和 LuCI 会话信封、允许配置预览、明确拒绝启用，以及网络和防火墙配置文件的校验值。界面预览里的接管禁用无法经 RPC 或已保存的配置解除。 [iStoreOS 22.03/24.10 防火墙切换说明](https://github.com/istoreos/istoreos/discussions/2351)

### 已安装的 LuCI 工作区

- 在已有预览后台的 E20C 上，通过 LuCI「系统 → 软件包」将 `luci-app-sailvia` 从 `0.1.0~preview1-2` 升级到 `0.1.0~preview1-3`。本次在 macOS 按 E20C 包格式封装界面文件，沿用旧包的安装脚本；上传前后核对 IPK SHA-256，安装后通过 Motty 逐项比对 14 个文件。未替换后台或修改接管、DNS、防火墙配置。
- 在 ego-browser 中直接加载已安装的 LuCI 页面。实机 Argon 深色和标签页临时切换的浅色均检查五个页签、标题背景、图标、锁定开关和 390 px 窄屏。打开导入对话框并取消；用 `example.test` 编辑规则，核对变更预览后放弃草稿。未提交订阅或接管请求。
- 另在隔离页面用脱敏 RPC 样本检查横向与纵向四段路径、未知出口、筛选返回、数据过期、校验错误、轮询期间的草稿冲突、诊断失联、确认导入、应用失败与回滚提示。只读权限按前端标志模拟。未把模拟结果计作真机流量验收。
- 旧版后台只返回节点名，不返回节点协议或持久化的规则备注。路径不从规则列表推算编号。诊断仅显示最近错误及本页操作，应用期间只显示已返回的预检结果和待完成步骤。完整固件上的接管、只读账号及 PassWall 2 对照仍待验收。

## 单设备分流隔离实测

使用无外部网卡的 ARM64 虚拟机，运行 OpenWrt 24.10.6（`armsr/armv8`）用户态、LinuxKit 7.0.14 内核、fw4、nftables 1.1.1、iproute2 6.11.0、conntrack 1.4.8 和 Mihomo v1.19.29。后台由源码交叉编译，未安装到 E20C。两台客户端、上游 HTTPS 订阅、DNS、两个 SOCKS5 节点和目标服务器均在虚拟网络中。通过 rpcd / ubus 操作 Sailvia，使用真实 TCP、UDP 套接字，比较目标服务器看到的源地址与 `ubus call sailvia connections` 返回值。未使用真实订阅或访问公网目标。

### 路径核对

只选中 `192.0.2.28`。上游看到的普通路由出口为 `203.0.113.1`，Lab-A 和 Lab-B 分别为 `203.0.113.3` 和 `203.0.113.4`。以下均为文档示例地址。

| 测试 | 核心报告 | 目标端看到的来源 |
| --- | --- | --- |
| 设备规则优先，访问 `edge.sailvia.test` | SrcIPCIDR → DIRECT | `203.0.113.1` |
| 域名后缀优先，同一目标新建 TCP 连接 | DomainSuffix → 默认代理 → Lab-A | `203.0.113.3` |
| 改选 Lab-B 后新建 TCP 连接 | DomainSuffix → 默认代理 → Lab-B；旧连接仍显示 Lab-A | `203.0.113.4` |
| 精确域名 `direct.sailvia.test` 优先 | Domain → DIRECT | `203.0.113.1` |
| UDP 到 `203.0.113.11` / `203.0.113.12` | IPCIDR → 默认代理 → Lab-B / SrcIPCIDR → DIRECT | `203.0.113.4` / `203.0.113.1` |
| 自建最小 GeoSite 和 GeoIP 测试集 | GeoSite lab、GeoIP xy → 默认代理 → Lab-A | `203.0.113.3` |
| 未匹配的 `other.test` | Match → DIRECT | `203.0.113.1` |
| 未选设备 `192.0.2.29` 访问相同 TCP、UDP 目标 | 无 Sailvia 连接记录，不标为直连 | `203.0.113.1` |

- 两台设备向同一 DNS 地址发送 TCP/UDP 查询，仅选中设备收到 Mihomo 使用的系统 DNS 答案。停用后恢复原 DNS 答案。访问 LAN 第二个直连子网的主机保留客户端源地址。另一台设备不能直接连接内部 TCP 端口 17891、17892。
- 通过真实连接读取了源 IP、目标、规则、策略组、出口及双向字节数。LuCI 筛选和抽屉仍按上文脱敏样本验证，未做真机运行态界面对照。

### 故障与恢复

- 原规则在 `nft -c` 失败；在 TPROXY 语句同一行显式匹配 TCP/UDP 后通过。另复现 LAN 网桥开启 IPv4 过滤时 TCP 超时；修复后预览和应用均拒绝，网桥开关不变。仅在虚拟机内由测试程序切换到兼容条件，再进行后续测试。
- 用含 PassWall 标识的测试表和已占用的 17891 路由表分别触发冲突，拒绝接管，原有路由未删除。没有运行真实 PassWall 2。
- 占用监听端口使首次健康检查失败，确认退出接管。已有 v3 时注入接管规则写入失败，确认恢复 v3 并重新命中设备直连。订阅刷新返回 HTTP 503 后，v4 和两个节点保留；停用后手动刷新成功。ubus 响应不包含订阅测试参数。
- Geo 数据缺失时预览定位到具体规则；错误集合名被拒绝后，原 GeoSite 代理连接路径仍可复现。
- 正常停用后无 Sailvia 表、策略路由、本地路由或带标记的 DNS 映射，fw4 表仍在。分别注入策略路由、连接跟踪删除失败，确认报告失败、核心未重启、空表保留所有权；撤销故障并再次停用，清理成功。启用前、运行中、回滚及停用后均从两台设备取得 LuCI 登录表单（未认证 HTTP 403）。
- 虚拟机内 15 项 Go 测试全部通过，包括指定真实核心的 `TestMihomoValidation` 和启用 `TEST_SAILVIA_NFT=1` 的 `TestNftSyntax`。后者需要具备 NET_ADMIN 和 nft TPROXY 支持的隔离网络命名空间。

该实验不是完整 iStoreOS 固件或 E20C 接管验收，未覆盖真实外部节点、生产 Geo 数据、运行中卸载或其他插件共存。E20C 仍使用 fw3 和锁定的预览后台。

## iStoreOS 真机验收标准

1. 记录固件具体版本和架构、软件包管理器与版本、核心版本、firewall4、内核 TPROXY 状态、系统 DNS 和已安装的透明代理插件。
2. 用两台设备对照。仅选中其中一台，确认 TCP、UDP、DNS、LuCI 管理访问。另一台维持原有网络表现。加入直连、代理、匹配与缺失的 GeoSite/GeoIP、优先级互换的用例。以运行数据核对目标、规则、组、实际出口和字节数。
3. 模拟订阅刷新失败、透明代理冲突、首次核心启动失败、已有配置的启动失败。确认订阅旧内容保留、冲突明确、首次失败退出接管、已知可用配置恢复。停用及卸载后检查 Sailvia 的 nftables 表、路由、DNS 重定向以及其他服务状态。
4. 用 iStoreOS 原主题检查浅深色、窄屏详情、只读用户与管理员。对照 PassWall 2 页面。仓库截图用于当前样式和布局参考，iStoreOS 像素级比对仍待验收。
5. 核实证据后勾选真机任务。足以说明支持的固件和架构全部通过后再标记正式支持并归档。
