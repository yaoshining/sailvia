# 私网隧道路径

## ADDED Requirements

### Requirement: 自动识别私网路径的来源和目标
fw3 试用构建 SHALL 使用「接管范围」选中的设备作为 Tailscale 路径来源。若设备为下级路由器，系统 SHALL 识别经其 IPv4 和 LAN 接口的已有私有子网路由，且不得扩大 Mihomo 或 DNS 接管。系统 SHALL 从既有 Tailscale 状态与路由识别可用的对端 IPv4 地址，并在应用前展示范围。

#### Scenario: 电视通过下级路由器访问 tailnet
- **WHEN** 管理员选择下级路由器、启用 Tailscale 路径，且 iStoreOS 已有经该路由器返回电视子网的路由
- **THEN** 预览自动列出该子网与识别到的 Tailscale 对端，确认后对应流量经 `tailscale0` 转发

#### Scenario: 未发现下级路由
- **WHEN** 未发现经所选下级路由器的可用子网路由
- **THEN** 仅保留所选设备的来源地址，并解释 NAT 与无 NAT 的区别；不新增静态路由

#### Scenario: 预览被替换或范围改变
- **WHEN** 确认请求未携带当前私网预览的标识，或重新识别的来源、目标和预览不一致
- **THEN** 拒绝应用，保留当前运行配置，要求重新预览

### Requirement: 不回落到默认出口
已确认的目标失去匹配的 Tailscale 路由时，Sailvia SHALL 阻断该匹配范围；显式撤销后 SHALL 恢复原有路由策略。

#### Scenario: 撤回目标路由
- **WHEN** 已确认的目标失去覆盖它的 Tailscale 路由，即使仍有默认出口
- **THEN** 命中流量不会经默认出口发送

#### Scenario: fw3 重载丢失自有链
- **WHEN** fw3 重载清除了 Sailvia 的入口分类链，或表 52 撤回确认目标的路由
- **THEN** 所选范围不得落入默认出口
- **AND** 若监控发现私网链缺失，只有其余自有链未改变、无所有权冲突且全部私网链重新验证后，才恢复私网查表；只补建完全缺失的自有链，不重载 fw3 或恢复代理接管

#### Scenario: 明确撤销
- **WHEN** 管理员关闭 Tailscale 路径后应用或停用接管
- **THEN** Sailvia 只移除自有规则，不改动 Tailscale 客户端配置

### Requirement: 私网 SNAT 必须绑定入口
fw3 试用构建 SHALL 只为从已确认 LAN 入接口、来源和目标进入且从 `tailscale0` 发出的原方向流量建立 Sailvia SNAT，不得用此路径为其他流量放开转发。

#### Scenario: 相同五元组从其他接口进入
- **WHEN** 已选流量已建立 SNAT，同样的源/目标地址、协议和端口从另一入接口进入
- **THEN** 该流量不采用 Sailvia 的策略查表或既有 SNAT 映射，既有系统路由和防火墙继续决定其路径
