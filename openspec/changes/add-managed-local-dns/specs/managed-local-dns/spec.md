## ADDED Requirements

### Requirement: 默认关闭、独立 DNS 生命周期

Sailvia SHALL 仅在显式启用时管理自己可验证的 loopback、非 53 DNS-only 实例，不改变系统 dnsmasq、DHCP/RA 或代理节点。

#### Scenario: 未启用

- **WHEN** 没有启用托管 DNS
- **THEN** 不启动托管解析器，保持原解析及接管行为

### Requirement: 精确域名与 IPv4 答案

Sailvia SHALL 只接管启用记录的完整 FQDN；同名 A 返回已提交 IPv4，同名 AAAA、HTTPS、SVCB 返回 NOERROR 无答案，不访问原解析器。其他名称使用原分流路径。

#### Scenario: 同名与子域

- **WHEN** 托管 `svc.lab.test` 后查询该名称以及 `other.svc.lab.test`
- **THEN** 只有 `svc.lab.test` 命中托管记录，子域维持已有处理

### Requirement: 原子更新与恢复

Sailvia SHALL 在托管事务发布前完成记录、安全边界和 resolver 校验；失败时保留已提交快照。普通记录事务 SHALL 不执行核心重启、代理切换或接管规则更新。

#### Scenario: 候选进程失败

- **WHEN** 新快照的解析器无法启动、通过探针或保存
- **THEN** 拒绝发布新数据，仍用旧快照；故障时不把已托管名称泄漏至原路径

#### Scenario: 提交后重新启动

- **WHEN** 从已提交的快照恢复
- **THEN** 重新创建托管进程并核验查询，不以未验证的配置替换原接管
