## Purpose

让 OpenWrt 管理员独立管理 Sailvia 的 GeoIP 和 GeoSite 数据来源，在不修改系统软件包文件的前提下安全更新，并能恢复上一版数据。

## ADDED Requirements

### Requirement: 独立设置 Geo 数据来源

Sailvia SHALL 在「设置与诊断」中为 GeoIP 和 GeoSite 分别提供保留现有来源、使用预设和填写公开 HTTPS URL 的选项。具有写权限的管理员才可变更来源。仅保存来源 SHALL NOT 下载数据或改变已生效的数据库。

#### Scenario: 升级后保留原数据

- **GIVEN** 路由器已经使用系统 Geo 数据或 Sailvia 本地文件
- **WHEN** 安装带有 Geo 数据管理的新版本
- **THEN** 原来源和接管状态保持不变，且不发起下载

#### Scenario: 只指定 GeoSite URL

- **WHEN** 管理员保存一个有效的 GeoSite URL
- **THEN** GeoIP 来源和两种数据的生效版本保持不变

#### Scenario: 非管理员操作

- **WHEN** 只读用户调用保存、更新、应用或回滚接口
- **THEN** 后台拒绝，且不下载、不改数据或配置

### Requirement: 下载和校验候选数据

Sailvia SHALL 支持手动选择一项或两项下载，限制时间、大小与重定向，仅允许通过 TLS 校验的公开 HTTPS 地址。Sailvia SHALL 用当前 Mihomo 和候选数据校验已应用配置及已保存草稿（如有）中已启用的流量及 DNS Geo 引用。成功只生成待应用数据，不改变运行中的版本。

#### Scenario: GeoSite 缺少固定出口 DoH 集合

- **WHEN** URL 返回有效的 GeoSite 文件，但缺少当前固定出口 DoH 或已保存草稿引用的启用集合
- **THEN** 更新失败并提示校验问题，已生效的文件与连接不变

#### Scenario: 下载失败或目标不允许

- **WHEN** 下载超时、文件过大、TLS 校验失败或跳转至内网地址
- **THEN** Sailvia 拒绝候选并清理未完成文件，保留已生效的数据

#### Scenario: 成功下载单项

- **WHEN** 管理员只下载 GeoIP 且候选通过校验
- **THEN** 页面显示来源、下载时间、大小和待应用状态，当前 GeoIP 与 GeoSite 仍在生效

### Requirement: 确认应用及独立回滚

Sailvia SHALL 在明确确认后应用候选数据，并按项保留上一版。在应用或回滚前 SHALL 校验完整的文件集及当前配置；如果来源、配置或候选依赖的已生效文件已变更，过期确认 SHALL 被拒绝。应用失败 SHALL 保留或恢复原数据及原接管状态。

#### Scenario: 双项更新部分失败

- **WHEN** 同时更新 GeoIP 和 GeoSite，但其中一项未通过校验或应用后健康检查失败
- **THEN** 两项都不切换到新版本，既有规则、DNS 配置和系统数据文件保持不变

#### Scenario: 单独回滚 GeoSite

- **WHEN** 管理员确认回滚 GeoSite，且旧版与当前 GeoIP 及现有配置重新校验通过
- **THEN** 仅恢复 GeoSite，GeoIP、节点和规则不变

#### Scenario: 服务停用时更新

- **WHEN** 在停用状态确认应用有效数据
- **THEN** 数据保存供下次启用使用，服务仍停用且不建立接管
