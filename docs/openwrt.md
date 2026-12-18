# OpenWrt 目录约定

首版计划拆成两个 OpenWrt 软件包。现在只建立目录，尚未提供软件包 Makefile 或安装脚本。

| 目录 | 职责 |
| --- | --- |
| [`luci-app-sailvia/htdocs/`](../apps/openwrt/luci-app-sailvia/htdocs/) | LuCI 页面和静态资源，用于编辑规则、查看连接路径。 |
| [`luci-app-sailvia/root/`](../apps/openwrt/luci-app-sailvia/root/) | LuCI 菜单、访问权限等需要安装到路由器文件系统的文件。 |
| [`sailvia/files/`](../apps/openwrt/sailvia/files/) | 路由器端服务的默认配置、启动脚本和运行时文件。 |

LuCI 负责展示和提交配置，路由器端服务负责校验、应用和回滚 Mihomo 配置。查看连接时，页面展示服务返回的命中规则、策略组和实际出口，不在前端重新推算分流结果。

## 跨端复用

- 各端需要共同理解的数据结构放在 [`shared/schemas/`](../shared/schemas/)，例如连接路径。OpenWrt 专有的配置和服务管理细节留在 `apps/openwrt/`。
- [`shared/fixtures/`](../shared/fixtures/) 只放虚构或脱敏的测试数据。真实订阅和本地调试配置放在仓库根目录的 `local/`，该目录已被 Git 忽略。
