# cpa-pool-router

`cpa-pool-router` 是面向 **CLIProxyAPI (CPA) v8+** 的原生 C-Shared 路由与拦截插件（Schema Version `8`）。它直接运行在 CPA 进程内部，将 `cpa-pool` 计算出的计划路由规则编译为全平台 O(1) 内存索引，实现纳秒级密钥拦截与多凭证/多供应商严格隔离调度。

## 核心能力

1. **请求前置拦截（`request.intercept_before`）**
   - 仅通过 `caller_scope` 哈希查表，不读取请求体（`request_interceptor_omit_body_before: true`）。
   - **未绑定用户的 API Key**：默认返回 `HTTP 403`（`code: "unbound_api_key"`），除非 `default_allow_unbound: true`。
   - **所属计划全部耗尽或不在有效周期**：返回 `HTTP 403`（`code: "plan_quota_exhausted"`）。
2. **全平台候选调度过滤（`scheduler.pick`）**
   - 跨优先级生效（`scheduler_across_priorities: true`）。
   - 预编译索引同时覆盖：
     - **任意平台凭证**：`credsByProvider[provider]`（支持 Codex、Claude、Antigravity、Kimi、xAI、Devin、Meta 等，按 `ID` / `file_name` / `source` / `auth_index` 精确匹配）；
     - **任意 AI 供应商**：`providers` 与 `compatNames`（支持 `openai-compatible-*` 及全部 API-Key 供应商）。
   - 若用户所属计划命中的可用候选仅 1 个，直接选中；若命中多个，通过 `ExcludeCandidates` 剔除未授权候选并委托 CPA 内置策略（`round-robin` 或 `fill-first`）；若命中 0 个，返回 `auth_unavailable` 严格拒绝，绝不泄漏到其他凭证或供应商。
3. **推拉双同步与版本防乱序（`management_api`）**
   - `GET /v0/management/plugins/cpa-pool-router/status`：查看插件运行状态、规则版本号、已加载密钥数与同步错误信息。
   - `POST /v0/management/plugins/cpa-pool-router/sync`：支持带规则体主动推送（需校验 `X-Router-Token`，低版本乱序推送自动忽略）或空体触发立即拉取。
   - 后台定时按 `ETag / If-None-Match` 条件拉取 `cpa-pool` 的 `/api/internal/router-rules`（无变更返回 `304 Not Modified`）。

## 构建插件

需要 **Go 1.24+** 与系统 C 编译器（`gcc` / `clang`）：

```bash
cd cpa-pool-router
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -ldflags="-s -w" -o ../bin/cpa-pool-router.so .
```

> 产物仅需部署 `cpa-pool-router.so`（生成的 `.h` 头文件无需拷贝到 CPA）。目标机器的 OS/Arch 与 glibc 版本应与编译环境一致（或在同一基础镜像中构建）。

## CLIProxyAPI v8 配置示例

将 `cpa-pool-router.so` 放入 CPA 的 `plugins/` 目录，在 CPA `config.yaml` 中添加（也可在 `CPA-Pool → 计划管理 → 路由插件` 中直接一键复制）：

```yaml
plugins:
  enabled: true
  dir: ./plugins
  configs:
    cpa-pool-router:
      enabled: true
      rules_url: http://127.0.0.1:18317/api/internal/router-rules
      sync_token: "<从 CPA-Pool 复制的同步令牌>"
      poll_interval_seconds: 15
      default_allow_unbound: false
      delegate_builtin: "round-robin"
```

### 配置项说明

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `enabled` | `true` | 是否启用拦截与调度逻辑 |
| `rules_url` | `""` | `cpa-pool` 的 `/api/internal/router-rules` 拉取地址 |
| `sync_token` | `""` | 与 `cpa-pool` 一致的 `X-Router-Token` 同步密钥 |
| `poll_interval_seconds` | `15` | 后台条件拉取间隔（最小 `3` 秒） |
| `default_allow_unbound` | `false` | 首次同步前的未绑定密钥默认策略；同步成功后由 `cpa-pool` 下发值接管 |
| `delegate_builtin` | `"round-robin"` | 多个授权候选共存时委托 CPA 的内置调度器（`round-robin` 或 `fill-first`） |

## 验证与热路径压测

```bash
cd cpa-pool-router
go test -v -race -count=1 ./...
go test -bench=BenchmarkRouterEngineHotPath -benchmem ./...
```

典型基准结果（Linux amd64）：
- `InterceptBefore_Eligible`: **~14.7 ns/op**, `0 B/op`, `0 allocs/op`
- `Pick_MixedCandidates`: **~334 ns/op**, `64 B/op`, `1 alloc/op`

查看实时状态：

```bash
curl -H "Authorization: Bearer <CPA_MANAGEMENT_KEY>" \
  http://127.0.0.1:8317/v0/management/plugins/cpa-pool-router/status
```
