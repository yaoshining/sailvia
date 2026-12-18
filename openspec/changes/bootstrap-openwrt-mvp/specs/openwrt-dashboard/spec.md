## ADDED Requirements

### Requirement: 提供 Sailvia 导航
系统 SHALL 在 LuCI 的服务菜单下提供约定的五个页签并保留原有管理外壳。

#### Scenario: 打开 Sailvia
- **WHEN** 已登录管理员从服务菜单打开 Sailvia
- **THEN** 默认显示概览，可切换另四个页签，其他插件页面外观不变

### Requirement: 展示服务状态
系统 SHALL 展示核心版本、运行状态、当前配置及最近错误，并提供脱敏诊断。

#### Scenario: 配置应用失败
- **WHEN** 管理员打开设置与诊断
- **THEN** 能看到失败阶段和原因，订阅凭据不出现在界面日志或诊断输出
