## Why

E20C 的 iStoreOS 22.03 使用 fw3，现有预览版不能接管。迁移已使用的 PassWall 2 还需要保留多来源节点、规则优先级与固定出口，而非把所有规则都指向默认代理。

## What Changes

- 增加单独构建的 fw3 试用版，沿用设备确认、冲突拦截、健康检查及失败回滚。保留原锁定预览和 fw4 构建。
- 在「订阅与节点」中独立管理各条订阅，按来源查看节点。按优先级管理分流组、固定节点、GeoSite、GeoIP、域名与网段，停用时可校验并保存。
- E20C 上现有配置仅做一次性本机整理，不在产品中实现其他插件的迁移功能。
- 增加独立 DNS 分流、非空测速组选路、传输/入站条件和显式的路由器本机 IPv4 接管；默认停用，不迁移全网或 IPv6，不自动停用其他插件。已保存的生产草稿不触发网络任务。

## Capabilities

### New Capabilities

- `legacy-router-capture`: fw3 设备单 IPv4 接管与安全恢复。
- `native-subscription-routing`: 原生多订阅和分组分流规则。

### Modified Capabilities

无。

## Impact

涉及 OpenWrt 两个包、LuCI 写权限、私有状态和 E20C 构建。源 UCI、现有服务和系统防火墙配置保持原样。真机切换须另行确认测试设备和维护窗口。
