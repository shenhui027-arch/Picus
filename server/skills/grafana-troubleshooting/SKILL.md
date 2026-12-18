---
name: grafana-troubleshooting
description: "Grafana 面板空白、数据源报错、组织内看不到面板或统一告警评估失败时，按组织和数据源 UID 核对可见性、Grafana 自身数据库、插件健康与规则组状态。Prometheus 确有抓取失败选 prometheus-troubleshooting，外部 Alertmanager 已收告警但漏发选 alertmanager-troubleshooting。"
compatibility: "grafana >=9.5 <13"
metadata:
  category: "可观测性"
  description.en: "When Grafana panels fail, data sources error, org dashboards are missing, or unified alert rules fail to evaluate, inspect org/data source UID visibility, Grafana DB, plugin health, and rule groups. Use prometheus-troubleshooting for scrape failures or alertmanager-troubleshooting for alert delivery."
  description.zh-TW: "Grafana 面板空白、資料來源報錯、組織內看不到面板或統一告警評估失敗時，按組織和資料來源 UID 核對可見性、Grafana 自身資料庫、外掛健康與規則組狀態。Prometheus 確有抓取失敗選 prometheus-troubleshooting，外部 Alertmanager 已收告警但漏發選 alertmanager-troubleshooting。"
  title: "Grafana 故障排查"
  title.zh-TW: "Grafana 故障排查"
  title.en: "Grafana troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

Grafana 页面报错、数据源不可用、规则评估异常或组织资源不可见时，先确认故障实例和时间窗，再用自带工具核对实例数据库、数据源、统一告警或组织权限。

## 步骤

1. 用 `grafana.health` 确认版本和 Grafana 自身数据库状态。
2. 面板无数据时，用 `grafana.org`、`grafana.datasources` 确认组织与数据源 UID。11 起可按需探测支持检查的插件。较早版本用配置和数据源服务端证据核对。
3. 用 `grafana.alert_rules`、`grafana.alert_instances` 对照规则评估和实际结果，再查通知日志。

## 用操作核对

- `grafana.health`。查看数据库连接状态和版本，用于区分 Grafana 自身故障和数据源故障。
- `grafana.datasources`。查看脱敏投影的 UID、类型、默认状态和端点，定位异常数据源。
- `grafana.datasource_health`（`uid=<数据源 UID>`）。11 起可按 UID 触发已实现该检查的插件，核对下游连通性。
- `grafana.admin_stats`。查看实例级统计，用于核对升级或迁移后的组织、用户和面板规模。
- `grafana.settings`。查看遮蔽后的服务端设置，核对数据库、认证和通知相关配置。
- `grafana.search`（`type=<可选值>, limit=50`）。按类型和条数查当前账号可见的面板或文件夹元数据，核对组织与权限。
- `grafana.alert_rules`。核对规则组健康、错误和运行状态，区分数据源异常及规则评估失败。
- `grafana.alert_instances`。核对当前 Alertmanager 的告警实例和状态，结合规则评估和通知日志定位。
- `grafana.service_accounts`（`limit=50`）。有限分页查看组织内的服务账号元数据，核对账号状态和权限范围。
- `grafana.org`。核对当前会话所在组织，解释同一 UID 在不同账号下的可见性差异。

## 自带工具

使用 `run_skill_tool` 选择有登记地址的 Edge。同类连接有多个时指定 `connection`。用 `load_skill` 返回的调用名填写 `tool`。
遇到端点或版本差异时用 `grafana_get` 选择白名单内的只读请求，按结果中的版本和错误记录证据缺口。

## 版本差异

| 版本 | 差异 |
|---|---|
| 9.x | `/api/datasources/uid/:uid/health` 不可用，9.5.21 实测为 404。用 `/api/datasources` 的配置和 Prometheus 侧的就绪、抓取或查询结果交叉核对。 |
| 10.x | 目录仍使用数据源配置和 Prometheus 侧取证。统一告警端点依赖功能是否启用。 |
| 11–12.x | 按当前组织和服务账号权限解释可见性。管理统计和设置需要服务端管理员的 Basic 认证。 |

## 判断依据

- 实例数据库健康与数据源健康分别判断。数据源检查会触发插件自己的下游探测，404 先核对插件能力。
- 规则组的评估错误和当前激活告警分开核对。对照同一组织，避免把权限不足当作数据缺失。
- 使用 `grafana.search` 确认对象可见后，再核对面板或文件夹映射。
- 当前组织可读目标资源，数据库健康、目标数据源探测和规则评估成功时，只记录已检查的路径正常。

## 需要人来做的后续

由组织管理员核对数据源和服务账号权限、Grafana 配置版本及告警路由。涉及凭据变更或插件配置变更时走审批。

## 参考

- [Grafana 官方资料](https://grafana.com/docs/grafana/latest/developers/http_api/)
