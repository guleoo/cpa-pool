# CPA-Pool Backend

`cpa-pool/backend` 是 CPA-Pool 控制面的 Go 后端（纯 Go SQLite 实现 `modernc.org/sqlite`，零 CGO 依赖即可编译主程序）。

## 目录结构

```text
backend/
├── cmd/cpa-pool/          # 命令行入口（install/uninstall/start/restart/stop/status/update/cpa/migrate/serve/doctor）
├── internal/
│   ├── pool/              # 薄封装抽象层：CPAGateway、FakeCPAGateway、AdapterRegistry 与各供应商 Adapter
│   ├── cpamanager/        # 托管 CPA 生命周期、版本管理、插件配置与 Linux/macOS/Windows 系统服务适配
│   ├── app/               # 业务逻辑与 HTTP API（资源池同步、计划模式、路由同步、凭证/供应商、巡检、用量采集与归档）
│   ├── httpserver/        # HTTP 服务器生命周期与优雅退出
│   ├── platform/cpahttp/  # CPA 管理请求基础辅助
│   ├── pricecatalog/      # models.dev / LiteLLM / OpenRouter 价格目录拉取
│   └── security/          # 密码哈希与会话安全工具
└── migrations/            # 单基线 SQLite 迁移（202611280001_initial_schema.sql）
```

## 运行与子命令

在 `backend/` 目录下运行：

```bash
go mod download
go run ./cmd/cpa-pool                   # 默认：执行数据库迁移 + 启动检查 + 前台启动 HTTP 服务
go run ./cmd/cpa-pool migrate           # 仅初始化/执行 goose 数据库迁移并退出
go run ./cmd/cpa-pool serve             # 仅在只读启动检查通过后前台启动服务（不修改 Schema）
go run ./cmd/cpa-pool doctor            # 仅执行只读启动健康检查并退出
cpa-pool install service                # 检查环境并注册 cpa-pool 系统服务
cpa-pool start / restart / stop / status # 启停/查看 cpa-pool 系统服务
cpa-pool uninstall service              # 卸载 cpa-pool 系统服务
cpa-pool update -v <x.x.x> / update lts # 更新 cpa-pool 主程序版本
cpa-pool cpa setup / install service / uninstall / start / restart / stop / update
```

## 构建单文件二进制

常规构建（从外部目录加载 `frontend/dist`）：

```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../bin/cpa-pool ./cmd/cpa-pool
```

内嵌前端资源构建（生产推荐）：

```bash
rm -rf internal/app/web/dist && mkdir -p internal/app/web/dist
cp -R ../frontend/dist/. internal/app/web/dist/
CGO_ENABLED=0 go build -tags embedded_frontend -trimpath -ldflags="-s -w" -o ../bin/cpa-pool ./cmd/cpa-pool
```

## 环境变量

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `CPA_POOL_ADDR` | `:18317` | 监听地址（支持 `host:port` 或 `:port`） |
| `CPA_POOL_DATA_DIR` | `<repo>/data` | 运行数据目录，默认 SQLite 位于 `<DATA_DIR>/db/cpa_pool.sqlite3` |
| `CPA_POOL_FRONTEND_DIST` | `<repo>/frontend/dist` | 外部前端构建目录（设置后优先于内嵌资源） |
| `CPA_POOL_REPO_ROOT` | 自动探测 | 仓库根目录覆盖 |
| `GOMEMLIMIT` | `72MiB`（程序内默认软上限） | Go GC 内存软上限，用于低配宿主机控 RSS |

> 上述变量均自动向下兼容旧前缀 `CPA_HELPER_NEXT_*` 与 `CPA_HELPER_*`。

## 测试与验证

由于 `internal/pool` 提供了纯内存的 `FakeCPAGateway`，核心资源池、多供应商计划计费与路由快照均可在**完全离线**环境下进行确定性测试：

```bash
go fmt ./...
go vet ./...
go test -count=1 ./...
go test -race -run "TestPool|TestPlan|TestRouter|TestCollectorSpool|TestAccountInspection" ./...
```
