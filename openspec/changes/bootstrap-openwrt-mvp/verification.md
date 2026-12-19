# OpenWrt 首版构建与验收

## 开发预览矩阵

| 固件环境 | 目标 | 包管理器 | 构建产物 | 核心 |
| --- | --- | --- | --- | --- |
| OpenWrt 24.10.6 官方 SDK | x86/64 | opkg | `sailvia`、`luci-app-sailvia`（.ipk） | Mihomo v1.19.29，amd64 v1 |
| OpenWrt 25.12.0 官方 SDK | x86/64 | apk | `sailvia`、`luci-app-sailvia`（.apk） | Mihomo v1.19.29，amd64 v1 |
| iStoreOS 22.03.7-2025051615 官方 E20C 镜像 | rockchip/rk35xx · aarch64_cortex-a53 | opkg | `sailvia`、`luci-app-sailvia`（.ipk 界面预览） | Mihomo v1.19.29，ARM64 |
| iStoreOS 22.03.7 实机（仅界面） | E20C · aarch64_cortex-a53 | opkg | 后台 `0.1.0~preview1-2`、LuCI `0.1.0~preview1-3` | 接管锁定，未启动核心 |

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

## iStoreOS 真机验收标准

1. 记录固件具体版本和架构、软件包管理器与版本、核心版本、firewall4、内核 TPROXY 状态、系统 DNS 和已安装的透明代理插件。
2. 用两台设备对照。仅选中其中一台，确认 TCP、UDP、DNS、LuCI 管理访问。另一台维持原有网络表现。加入直连、代理、匹配与缺失的 GeoSite/GeoIP、优先级互换的用例。以运行数据核对目标、规则、组、实际出口和字节数。
3. 模拟订阅刷新失败、透明代理冲突、首次核心启动失败、已有配置的启动失败。确认订阅旧内容保留、冲突明确、首次失败退出接管、已知可用配置恢复。停用及卸载后检查 Sailvia 的 nftables 表、路由、DNS 重定向以及其他服务状态。
4. 用 iStoreOS 原主题检查浅深色、窄屏详情、只读用户与管理员。对照 PassWall 2 页面。仓库截图用于当前样式和布局参考，iStoreOS 像素级比对仍待验收。
5. 核实证据后勾选真机任务。足以说明支持的固件和架构全部通过后再标记正式支持并归档。
