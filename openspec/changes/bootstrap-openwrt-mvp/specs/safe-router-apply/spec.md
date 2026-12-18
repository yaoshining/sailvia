## ADDED Requirements

### Requirement: 显式限定接管范围
系统 SHALL 安装后默认不接管流量，且遇到已知接管冲突时拒绝启用并说明原因。

#### Scenario: 先用一台设备试用
- **WHEN** 管理员仅启用一台测试设备且无冲突
- **THEN** 只接管该设备的适用流量，另一台设备与 LuCI 管理访问保持正常

### Requirement: 失败自动恢复
系统 SHALL 先验证配置再应用，启动或健康检查失败时恢复上一份可用配置和本插件的网络状态。

#### Scenario: 新配置通过语法但启动失败
- **WHEN** 应用触发核心启动失败
- **THEN** 自动回滚；首次启用无已知可用配置时退出接管，原网络与 LuCI 可达

### Requirement: 只撤销自身改动
系统 SHALL 在停用或卸载时撤销 Sailvia 自己的接管与 DNS 改动。

#### Scenario: 停用 Sailvia
- **WHEN** 管理员在正常使用后停用 Sailvia
- **THEN** 被接管设备恢复原有网络行为，其他防火墙配置和服务不被移除
