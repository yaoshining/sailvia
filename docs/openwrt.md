# Sailvia OpenWrt 首版开发预览

| 软件包 | 职责 |
| --- | --- |
| [`luci-app-sailvia`](../apps/openwrt/luci-app-sailvia/) | LuCI 的服务菜单、五个页签、访问权限及页面资源 |
| [`sailvia`](../apps/openwrt/sailvia/) | 路由器后台、Mihomo、订阅和规则校验、单设备接管与回滚 |

## 获取与验证

两种格式均为开发预览，按固件包管理器选一套。每套都含后台与 LuCI 包。构建矩阵、隔离检查和真机验收项记录在 [OpenSpec 验收](../openspec/changes/bootstrap-openwrt-mvp/verification.md)。

在 x86_64 Linux 上，使用 Go 1.26、OpenWrt SDK 主机依赖和以下命令构建。脚本下载并验证对应 SDK 和固定版本 Mihomo。

```sh
scripts/openwrt-build.sh ipk /tmp/sailvia-sdk-ipk /tmp/sailvia-build-ipk
scripts/openwrt-build.sh apk /tmp/sailvia-sdk-apk /tmp/sailvia-build-apk
```

## Radxa E20C 的 iStoreOS 22.03.7 界面预览

单独的 ARM64 双包面向 `rockchip/rk35xx`、`aarch64_cortex-a53` 和 opkg。LuCI 包的架构为 `all`。使用 iStoreOS 22.03 的打包工具构建，两个可执行文件为静态 AArch64 ELF。预览包仅依赖镜像已有的 LuCI、rpcd 和 CA 证书包，无需更换防火墙或安装内核模块。

启动时显示「界面预览 · 接管锁定」。可浏览五个页面和校验待应用的配置。编译时锁定接管，后台拒绝启用 RPC，启动和退出均跳过捕获网络设置。该包适用于查看页面，接管验收仍按 [OpenSpec](../openspec/changes/bootstrap-openwrt-mvp/verification.md) 执行。

已有 `sailvia 0.1.0~preview1-2` 的 E20C 可单独升级 `luci-app-sailvia_0.1.0~preview1-3_all.ipk`。在「系统 → 软件包 → 上传软件包」核对哈希后安装，重新打开「服务 → Sailvia 帆路」。界面使用新的 LuCI 入口，避免继续加载旧的 `app.js`。首次安装仍需配套的后台包。

## 试用范围

安装后接管处于停用状态。后台进程可回答 LuCI 状态查询。在支持接管的版本上，应用前在「设置与诊断」选择一台 LAN 测试设备或填写固定 IPv4 地址，并核对预览。设备名称来自 LuCI 主机提示，接管范围以源 IPv4 为准。局域网及路由器地址保留原有访问路径，选中设备的普通 TCP/UDP 流量可进入 Mihomo，53 端口 DNS 重定向仅限该设备。IPv6、其他设备、路由器自身流量及未被观察到的连接不出现在实时连接里。

需要 firewall4、nftables TPROXY 和正常的系统 DNS。其他透明代理、DNS 重定向、流量卸载或自定义策略路由可能拦截启用。如果 LAN 网桥开启了 IPv4 网桥过滤（`br_netfilter`），预览和应用会拒绝接管，以免出现服务运行但连接超时。Sailvia 不会修改网桥开关；不要为了试用而关闭现有网络依赖的过滤功能。

停用只移除 Sailvia 的接管。若提示清理失败，请先检查诊断，不能把核心停止当作网络已恢复。后台会保留可重试的防火墙表标记，在再次清理时核实策略路由和 DNS 连接跟踪。卸载保留 `/etc/sailvia/` 内的私有配置与手动放置的 Geo 数据，供重装或人工清理。

首版导入公开 HTTPS 地址提供的单个 Clash YAML 文档，读取其中的内联 `proxies`。已支持 SS、VMess、VLESS、Trojan、SOCKS5、HTTP 和 Hysteria2 的基础节点，是否可用以 Mihomo 校验为准。订阅规则、控制端、外部 provider 和 DNS 设置不被导入。手动刷新失败时保留上次的节点集合；成功后预览并应用可更新运行配置。运行中已存在的节点可直接切换，切换只作用于新连接。

GeoSite / GeoIP 使用管理员放置在 `/etc/sailvia/` 下的 `geosite.dat` / `geoip.dat`（内置 `GEOIP,lan` 除外）。缺失数据或不正确的集合名会在预览或应用前报错。连接路径来自 Mihomo 运行时，无法确认的出口或策略组显示未知；实时记录没有持久化。

随后台包提供的 Mihomo 对应 [v1.19.29 源码、许可证和发行说明](https://github.com/MetaCubeX/mihomo/tree/v1.19.29)。
