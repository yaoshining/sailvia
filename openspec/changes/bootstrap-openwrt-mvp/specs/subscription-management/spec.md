## ADDED Requirements

### Requirement: 导入兼容订阅
系统 SHALL 允许导入和手动刷新一条 Clash 兼容订阅，并将订阅节点与本地规则分开。

#### Scenario: 刷新失败
- **WHEN** 有效订阅已导入但本次刷新失败
- **THEN** 保留上次可用节点和配置，显示刷新失败且不泄露订阅地址中的凭据

### Requirement: 手动选择出口
系统 SHALL 允许在代理策略组中选择一个有效节点。

#### Scenario: 切换代理节点
- **WHEN** 管理员选择组中的另一节点后新建连接
- **THEN** 新连接实际使用选定出口；已有连接不会被标作已切换
