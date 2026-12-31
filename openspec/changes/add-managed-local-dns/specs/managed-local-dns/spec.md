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

### Requirement: 管理面与现有权限隔离

Sailvia SHALL 在现有认证授权边界管理本地 DNS，且不把本地记录或迁移数据加入通用状态、诊断日志或只读 ACL。未接入捕获的构建 SHALL 明示该限制，锁定预览版 SHALL 不启动解析器。

#### Scenario: 已授权预检并单独停用

- **WHEN** 管理员预检粘贴的源数据再单独停用已启用的解析器
- **THEN** 预检不读取系统数据或改变运行；停用保留已保存记录，不更改代理、系统 DNS 或捕获

#### Scenario: 预览构建与只读角色

- **WHEN** 访问锁定构建，或使用没有 Sailvia 写权限的会话
- **THEN** 不能调用记录列表、诊断、迁移或写入功能；既有角色权限保持不变

### Requirement: 原子更新与恢复

Sailvia SHALL 在托管事务发布前完成记录、安全边界和 resolver 校验；失败时保留已提交快照。普通记录事务 SHALL 不执行核心重启、代理切换或接管规则更新。

#### Scenario: 候选进程失败

- **WHEN** 新快照的解析器无法启动、通过探针或保存
- **THEN** 拒绝发布新数据，仍用旧快照；故障时不把已托管名称泄漏至原路径

#### Scenario: 提交后重新启动

- **WHEN** 从已提交的快照恢复
- **THEN** 重新创建托管进程并核验查询，不以未验证的配置替换原接管
