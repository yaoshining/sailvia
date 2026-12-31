# 自动识别下级子网与 Tailscale 设备（fw3 试用）

## 为什么
关联 [Issue #4](https://github.com/yaoshining/sailvia/issues/4)。电视可以位于下级路由器后面，且不应为了访问 tailnet 而安装客户端、保留自身 IP 或维护目标清单。

## 改什么
- 在「接管范围」区分普通设备和下级路由器。对下级路由器读取 iStoreOS 已有的 IPv4 路由，识别经该下一跳到达的私有子网。
- 在「分流规则」开启 Tailscale 私网路径；自动读取系统 Tailscale 的 IPv4 设备地址，预览并确认来源与目标，不需要手填目标 IP。
- 新范围只用于私网路径，不扩大 Mihomo 或 DNS 接管；不改变默认出口。确认过的目标在失去匹配隧道路由时不会回落到默认出口。

## 不做
不猜测或新增下级静态回程路由，不管理 Tailscale 登录或密钥，不发布本地 LAN；暂不纳入远端设备发布的其他网段、IPv6、fw4、WireGuard、Exit Node、私有 DNS 或反向访问。
