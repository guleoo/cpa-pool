# CPA-Pool 部署与运维指南

本文档覆盖 **CPA-Pool** 控制面与 **`cpa-pool-router`** CPA v8 插件的构建、部署、联调验证及低配宿主机运维指南。

---

## 1. 部署拓扑

推荐将 `cpa-pool` 与 `CLIProxyAPI (CPA) v8` 部署在同一内网宿主机或同一 Docker 网络中：

- **CLIProxyAPI v8**（默认 `127.0.0.1:8317`）：对外/对 Agent 提供 `/v1/*` 推理服务，加载 `plugins/cpa-pool-router.so` 插件并开启 Management API 与 Usage 广播。
- **CPA-Pool**（默认 `:18317`）：通过 CPA Management API 维护凭证/供应商/API Key 与同步资源池，通过 CPA 同端口 RESP `SUBSCRIBE` 订阅实时用量，并将计划路由规则推/拉同步给 `cpa-pool-router.so`。

> 出于安全考虑，建议仅将 CPA Management API 绑定在 `127.0.0.1` 或受控内网，切勿将 CPA 管理密钥暴露给浏览器或公网。

---

## 2. 方式一：Docker Compose 部署

仓库根目录已提供 [Dockerfile](../Dockerfile) 与 [docker-compose.yml](../docker-compose.yml)：

```yaml
services:
  cpa-pool:
    build: .
    image: cpa-pool:local
    container_name: cpa-pool
    restart: always
    network_mode: host
    environment:
      - TZ=Asia/Shanghai
    volumes:
      - ./data:/app/data
```

启动与查看日志：

```bash
docker compose up -d --build
docker compose logs -f cpa-pool
```

> 如需改用 `bridge` 网络，请映射 `18317:18317`，并确保容器可访问 CPA 的管理地址与插件可回连 `cpa-pool` 的 `/api/internal/router-rules`。

---

## 3. 方式二：单文件二进制 + 插件部署

### 3.1 构建控制面（内嵌前端）

```bash
# 1. 构建前端
cd frontend
npm ci
npm run build
cd ..

# 2. 嵌入静态资源并构建无 CGO 依赖的单文件二进制
rm -rf backend/internal/app/web/dist && mkdir -p backend/internal/app/web/dist
cp -R frontend/dist/. backend/internal/app/web/dist/
cd backend
CGO_ENABLED=0 go build -tags embedded_frontend -trimpath -ldflags="-s -w" -o ../bin/cpa-pool ./cmd/cpa-pool
cd ..
```

### 3.2 构建 CPA v8 路由插件

```bash
cd cpa-pool-router
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -ldflags="-s -w" -o ../bin/cpa-pool-router.so .
cd ..
```

### 3.3 CLI 子命令与托管 CPA 运维

`cpa-pool` 内置了控制面与托管 CPA 两套独立运维命令（托管 CPA 默认位于与 `cpa-pool` 同级目录的 `./cpa` 下，并注册为独立的 `cpa-pool-cpa` 系统服务，停止 `cpa-pool` 不会影响 CPA 运行）：

```bash
# CPA-Pool 控制面系统服务与版本运维（所有命令均先执行必要前置检查并输出简洁步骤摘要）
cpa-pool install service [-addr :18317] [-data-dir ./data]  # 检查环境与数据库并注册 cpa-pool 系统服务
cpa-pool uninstall service                                  # 检查、停止并卸载 cpa-pool 系统服务（保留数据）
cpa-pool start                                              # 启动 cpa-pool 服务
cpa-pool restart                                            # 重启 cpa-pool 服务
cpa-pool stop                                               # 停止 cpa-pool 服务（不影响 cpa-pool-cpa）
cpa-pool status                                             # 查看 cpa-pool 服务与健康状态
cpa-pool -v                                                 # 查看 cpa-pool 当前版本
cpa-pool update -v 0.2.0                                    # 将 cpa-pool 更新/切换至指定版本
cpa-pool update lts                                         # 将 cpa-pool 更新至最新稳定版

# CPA-Pool 前台/数据库辅助命令（Docker 默认使用无参数前台运行）
cpa-pool          # 默认：执行数据库初始化/迁移 -> 启动检查 -> 前台启动服务
cpa-pool migrate  # 仅执行数据库迁移并退出（适合发布前独立执行）
cpa-pool doctor   # 只读检查数据库版本、表结构与必需行，不修改数据库
cpa-pool serve    # 仅在只读启动检查通过后前台启动服务（供系统服务或受控环境调用）

# 托管 CPA 独立运维命令（适配 Linux / macOS / Windows 系统服务）
cpa-pool cpa setup [-d ./cpa] [-h 0.0.0.0] [-p 8317] [-y]  # 检查/拉取推荐版本 CPA、安装配置插件并注册 cpa-pool-cpa 服务
cpa-pool cpa status                                        # 查看托管 CPA、系统服务与路由插件状态
cpa-pool cpa -v                                            # 查看托管 CPA 当前安装版本
cpa-pool cpa install plugin                                # 单独检查并安装 cpa-pool-router 插件及配置
cpa-pool cpa install service                               # 单独检查并注册 cpa-pool-cpa 系统服务
cpa-pool cpa uninstall                                     # 检查、停止并卸载 cpa-pool-cpa 系统服务（保留目录与配置）
cpa-pool cpa start                                         # 启动 cpa-pool-cpa 服务
cpa-pool cpa restart                                       # 重启 cpa-pool-cpa 服务
cpa-pool cpa stop                                          # 停止 cpa-pool-cpa 服务
cpa-pool cpa update -v 8.1.18                              # 切换至指定版本 CPA
cpa-pool cpa update lts                                    # 更新至最新稳定版 CPA
cpa-pool cpa update default                                # 切换至推荐版本 CPA
```

各平台系统服务适配方式：
- **Linux**：优先注册 `systemd` 系统服务（root）或 `systemd --user` 用户服务（非 root），无 systemd 环境（如容器/WSL）自动回退为独立后台守护进程（`Setsid` + PID 文件）。
- **macOS**：自动注册 `launchd` LaunchDaemon（root）或 LaunchAgent（普通用户，`com.cpapool.cpa`）。
- **Windows**：管理员权限下通过原生 Windows SCM 注册 `cpa-pool-cpa` 系统服务，非管理员权限自动回退为计划任务（`schtasks`）+ 独立后台进程。

示例 `systemd` 服务片段：

```ini
[Unit]
Description=CPA-Pool Control Plane
After=network.target

[Service]
Type=simple
WorkingDirectory=/opt/cpa-pool
Environment=CPA_POOL_DATA_DIR=/opt/cpa-pool/data
Environment=CPA_POOL_ADDR=127.0.0.1:18317
Environment=TZ=Asia/Shanghai
ExecStartPre=/opt/cpa-pool/cpa-pool migrate
ExecStart=/opt/cpa-pool/cpa-pool serve
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
```

---

## 4. 接入 CLIProxyAPI v8

1. 将 `cpa-pool-router.so` 放入 CPA 配置指定的 `plugins.dir` 目录（例如 `./plugins/`）。
2. 启动 `cpa-pool`，访问 `http://127.0.0.1:18317` 完成首个管理员账号初始化。
3. 进入 **系统设置**，配置：
   - **CLIProxyAPI 地址**：例如 `http://127.0.0.1:8317`
   - **管理密钥**：与 CPA `management.secret-key` 对应
   - **开启实时用量采集**：`collector_enabled = true`
4. 如采用手动接入，可在 **系统设置 → 路由插件** 复制生成的 YAML 片段至 CPA `config.yaml`（使用 `cpa-pool cpa setup` 时此步骤已自动完成）：

```yaml
plugins:
  enabled: true
  dir: ./plugins
  configs:
    cpa-pool-router:
      enabled: true
      rules_url: http://127.0.0.1:18317/api/internal/router-rules
      sync_token: "<从 CPA-Pool 复制的令牌>"
      poll_interval_seconds: 15
      default_allow_unbound: false
      delegate_builtin: "round-robin"
```

5. 启动/重启 CPA，在 **系统设置 → 路由插件** 点击 **立即推送规则**，或通过命令行核验插件状态：

```bash
# 控制面健康与就绪检查
curl -sf http://127.0.0.1:18317/api/ready

# CPA 侧路由插件状态检查（应返回 synced_once: true 且 last_sync_error 为空）
curl -sf -H "Authorization: Bearer <MANAGEMENT_KEY>" \
  http://127.0.0.1:8317/v0/management/plugins/cpa-pool-router/status
```

---

## 5. 环境变量与存储说明

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CPA_POOL_ADDR` | `:18317` | HTTP 监听地址 |
| `CPA_POOL_DATA_DIR` | `<repo>/data` | 数据根目录（SQLite 位于 `<DATA_DIR>/db/cpa_pool.sqlite3`，Spool 位于 `<DATA_DIR>/collector_pending/`） |
| `CPA_POOL_FRONTEND_DIST` | `<repo>/frontend/dist` | 外部前端目录；设置后覆盖内嵌前端 |
| `CPA_POOL_REPO_ROOT` | 自动探测 | 显式指定项目根目录 |
| `GOMEMLIMIT` | `72MiB` | Go 内存软上限，用于低配 VPS 控制常驻内存 |

> 注：所有环境变量均向下兼容旧前缀 `CPA_HELPER_NEXT_*` / `CPA_HELPER_*`。

### 数据库与备份

- CPA-Pool 采用全新单基线 SQLite Schema，默认数据库文件为 `<CPA_POOL_DATA_DIR>/db/cpa_pool.sqlite3`（WAL 模式）。
- 在线热备份建议使用 SQLite 官方 `.backup` 命令，避免直接拷贝正在写入的 `-wal` 文件：
  ```bash
  sqlite3 data/db/cpa_pool.sqlite3 ".backup '/backup/cpa_pool_$(date +%F).sqlite3'"
  ```

---

## 6. 低配宿主机性能参考与排查

- **实测内存占用**：单文件内嵌前端的 `cpa-pool` 在与 CLIProxyAPI v8.1.4 联调并完成同步推送后，常驻内存 **RSS ≈ 20 MB**（远低于 100 MB 预算）。
- **常见排查**：
  - **插件未注册 / 启动报错**：确认 CPA 版本为 v8+、`plugins.enabled: true`，且 `cpa-pool-router.so` 所在架构与 glibc 版本匹配。
  - **推送返回 `HTTP 401`**：检查 CPA `management.secret-key` 与系统设置中管理密钥一致，且 `config.yaml` 的 `sync_token` 与 CPA-Pool 路由插件弹窗中的同步令牌一致。
  - **所有请求返回 `403 unbound_api_key`**：属于预期安全行为——CPA-Pool 默认拦截未绑定用户的 CPA Key，请先在「用户管理」中绑定或让用户在「API 密钥」页面创建密钥，并为其分配至少一个有效计划。
