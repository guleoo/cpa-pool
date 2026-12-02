<div align="center">
  <img src="frontend/public/logo.svg" alt="CPA-Pool Logo" width="96" height="96" />
  <h1>CPA-Pool</h1>
  <p><strong>面向 CLIProxyAPI 的多用户资源池、计划配额与隔离调度面板</strong></p>
  <p>
    <a href="README.md">English</a>
    <span> · </span>
    <strong>简体中文</strong>
  </p>
</div>

---

**CPA-Pool** 是配合 **CLIProxyAPI (CPA)** 使用的自托管多用户管理与配额分配面板。它把 CPA 中托管的所有 AI 账号凭证与 AI 供应商整合成统一资源池，让管理员可以按「计划」灵活切分额度给不同用户，并在 CPA 内部按计划隔离路由。

> **使用方式说明**：客户端 / Agent 的对话与模型请求依然直连 CPA，CPA-Pool 不中转请求，也不接管上游平台的 OAuth 登录授权；它专注于资源分配、配额控制、用量统计与日常维护。

---

## 核心功能

### 计划模式与额度分配
- **统一绑定任意凭证或 AI 供应商**：每个计划绑定 1 个上游凭证（Codex、Claude、Antigravity、Kimi、xAI、Devin、Meta 等）或 1 个 AI 供应商（OpenAI 兼容接口及各类 API Key 供应商）。
- **凭证按占比切分**：单个凭证可同时分配给多个计划使用（例如直接分配 98%），同一凭证下启用计划的占比合计超过 100% 时，编辑计划会给出警告并需确认。
- **动态窗口估算与固定预算**：窗口周期总额 `T`（已花 + 预计剩余）只在凭证侧由后端状态机计算一次并统一同步——凭证卡片直接展示 `T`，各计划直接按 `T × 占比` 计算预算池，无额外安全缓冲系数，无观测数据时按基线金额兜底；也支持固定总预算。
- **多种周期模式**：支持跟随资源官方窗口自动重置、按固定时长循环重置，或限定为单次起止时间段。
- **清晰的成员分配方式**：每个计划二选一采用「按占比分配」或「固定余额分配」，周期结束自动重置已用额度，并完整记录每次变更与周期日志。

### 密钥权限与路由隔离
- **一把 Key 畅用全部已分配计划**：用户创建的每个 API Key 都不需要单独绑定某个计划，自动共享该账号名下所有生效中的计划额度。
- **严格隔离、互不串号**：配套的 `cpa-pool-router` 插件在 CPA 内按用户所属计划精准筛选可用凭证与供应商；某个计划耗尽时自动停用该计划的路由权限，不会误消耗其他用户的凭证。
- **未绑定密钥默认拦截**：未归属到任何用户的 CPA API Key 默认拒绝访问，管理员也可按需调整放行策略。
- **单 Key 独立上限与请求测试**：用户可自主创建、轮换、编辑和删除自己的 API Key，为单把密钥设置累计消费上限，并直接在页面内发起对话测试验证可用性。

### 凭证与 AI 供应商管理
- **集中维护凭证配置**：按平台筛选、支持表格/卡片视图，提供 JSON 导入、配置编辑、批量启停、优先级与备注维护、模型排除规则、Token 刷新以及订阅与额度窗口查看。
- **跨周期累计用量与重置券**：展示凭证跨越明细保留期的累计调用与费用，支持查看 Codex 美元 Credits 余额及可用重置次数，并在人工确认后安全触发额度重置与冷却清除。
- **全量 AI 供应商维护**：支持新增、编辑、删除各类 CPA AI 供应商配置，并提供上游模型探测与可用模型汇总查询。

### 多平台账号自动巡检
- **自动停用与恢复**：支持对具备官方窗口额度的平台账号（如 Codex、Claude、Kimi 等）按全局或单凭证阈值定时巡检；剩余额度过低时自动禁用，窗口恢复后自动重新启用。
- **防误操作保护**：自动区分系统托管禁用与人工手动禁用，检测到外部手动改动时暂停自动接管，并保留完整的巡检状态与事件历史。

### 用量统计、请求明细与模型定价
- **全局与个人双视角看板**：查看总请求数、Token 消耗、费用、成功率、延迟与近 30 分钟实时负载，提供趋势图及用户、密钥、模型、供应商多维排行。
- **请求明细与失败排查**：支持按时间、用户、密钥、供应商、模型、接口、来源和失败状态筛选，展示凭证别名与全量筛选汇总，点击失败记录可查看并复制错误详情。
- **灵活的模型价格库**：支持按百万 Token 维护输入、输出、缓存读写、长上下文及 Fast 费率，支持一键同步主流模型公开价格并保留自定义手动定价。
- **中英双语与主题切换**：内置简体中文 / 英文界面切换，支持浅色、暗色及跟随系统主题。

---

## 快速开始

### Docker 一键启动

```bash
docker compose up -d --build
```

启动后打开 `http://127.0.0.1:18317`：
1. 创建首个管理员账号；
2. 在 **系统设置** 中填写 CLIProxyAPI 地址与管理密钥；
3. 在 **计划管理** 中点击「同步资源池」并创建计划；
4. 按 **计划管理 → 路由插件** 中的提示将 `cpa-pool-router` 配置片段加入 CPA 即可生效。

---

## 更多文档

- 计划模式规则与使用指南：[docs/plan-mode.md](docs/plan-mode.md)
- 部署、插件安装与运维说明：[docs/deployment.md](docs/deployment.md)
- 凭证累计用量与重置说明：[docs/credential-usage.md](docs/credential-usage.md)
- 系统架构与扩展设计：[docs/architecture.md](docs/architecture.md)
- 后端开发说明：[backend/README.md](backend/README.md)
- 路由插件构建与配置：[cpa-pool-router/README.md](cpa-pool-router/README.md)
- CLIProxyAPI 接口参考：[docs/cliproxyapi-api-reference.md](docs/cliproxyapi-api-reference.md)

---

## 致谢与许可

感谢 [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) 提供稳定的代理与插件能力支持。感谢 [walkingddd/CPA-Helper](https://github.com/walkingddd/CPA-Helper) 为本项目早期的多用户与用量管理奠定基础。也感谢 [seakee/CPA-Manager-Plus](https://github.com/seakee/CPA-Manager-Plus) 在供应商与凭证界面交互上带来的参考与启发。本项目基于 [MIT License](LICENSE) 开源。
