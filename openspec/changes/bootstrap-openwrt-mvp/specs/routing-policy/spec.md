## ADDED Requirements

### Requirement: 按顺序匹配规则
系统 SHALL 支持源 IP/CIDR、域名/后缀、目的 CIDR、GeoSite、GeoIP，按列表顺序首条命中，未命中走显式默认策略。

#### Scenario: 两条规则同时命中
- **WHEN** 同一连接同时满足靠前的设备直连和靠后的域名代理规则
- **THEN** 以设备直连为准，调换顺序并应用后新连接改走代理

### Requirement: 禁止无效规则生效
系统 SHALL 在应用前发现无效规则、未知出口和缺失的 Geo 数据。

#### Scenario: 缺少 Geo 数据
- **WHEN** 管理员尝试应用引用不存在的 GeoSite 集合的配置
- **THEN** 提示具体规则及原因，当前有效配置不变
