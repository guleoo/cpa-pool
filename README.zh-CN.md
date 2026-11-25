<div align="center">
  <img src="frontend/public/logo.png" alt="CPA-Helper Logo" width="104" height="104" />
  <h1>CPA-Helper</h1>
  <p><strong>面向 CLIProxyAPI 的本地自托管多用户管理面板</strong></p>
  <p>用量统计 · 请求追踪 · 用户余额 · API 密钥管理 · 模型价格维护 · Codex 凭证巡检</p>
  <p>
    <a href="README.md">English</a>
    <span> · </span>
    <strong>中文</strong>
  </p>
  <p>
    <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white" alt="Go 1.25+" /></a>
    <a href="https://vuejs.org/"><img src="https://img.shields.io/badge/Vue-3.5+-42b883?logo=vuedotjs&logoColor=white" alt="Vue 3.5+" /></a>
    <a href="https://vitejs.dev/"><img src="https://img.shields.io/badge/Vite-5.4+-646cff?logo=vite&logoColor=white" alt="Vite 5.4+" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-yellow.svg" alt="MIT License" /></a>
  </p>
</div>

---

CPA-Helper 是面向 CLIProxyAPI / CPA 用户的本地自托管多用户管理面板，用于集中管理用量统计、请求明细、用户账号、API Key、模型价格、可用模型以及 Codex auth file 巡检维护。

它支持按用户隔离 API Key 与用量数据：每个用户都可以独立创建和管理自己的 Key，并查看属于自己的请求、Token 与费用统计；管理员可以创建或禁用普通用户账号，查看全局用量和用户维度明细，适合个人、小团队或共享 CPA 服务的内网场景。项目采用 Go + SQLite + Vue 3 + Vite 构建，默认将运行数据写入仓库根目录的 `data/` 目录。

需要说明的是，Agent 发起的模型请求仍由 Agent 直接发送到 CPA，CPA-Helper 不代理或中转这些请求；它只调用 CPA 的 usage 队列、API KEY 创建与删除、凭证管理等接口，用于用量查看、密钥管理和凭证维护。

## 目录

- [项目特点](#项目特点)
- [截图预览](#截图预览)
- [技术栈](#技术栈)
- [目录结构](#目录结构)
- [环境要求](#环境要求)
- [快速开始](#快速开始)
- [配置说明](#配置说明)
- [开发与检查](#开发与检查)
- [贡献](#贡献)
- [许可证](#许可证)

## 项目特点

- **用量统计与费用估算**：按全局、用户和当前账号视角统计请求数、Token、成功率、延迟、模型分布和费用，并提供趋势图、排行榜和筛选视图。
- **请求明细追踪**：管理员可按时间、用户、API Key 描述、服务商、模型、接口和失败状态筛选全局请求；普通用户只查看自己账号下的请求详情。
- **AI 提供商管理**：管理员可以维护已连接 CPA 的提供商配置、模型、密钥和优先级，并执行模型发现与健康检查。
- **凭证列表**：管理员可以按平台浏览凭证、导入导出认证文件、查看额度，并执行单项和批量维护。
- **用户与权限管理**：支持管理员和普通用户视图，管理员可创建、禁用普通用户账号，并维护用户昵称、登录账号、密码和角色。
- **用户余额与 Key 自动暂停**：用户默认不限制余额；管理员可设置每月余额和不限时余额，用量按当前模型价格折算为 USD，优先扣每月余额，不足再扣不限时余额，余额耗尽后只暂停该用户的 CPA API Key。
- **API Key 生命周期管理**：每个用户都可以独立创建、编辑、复制和删除自己的 API Key，并同步到 CPA；用量会按用户维度独立统计和展示，每个 Key 都提供请求说明和真实请求测试。
- **模型价格维护**：所有模型（包括图片模型）统一按 USD / 百万 Token 维护输入、输出、缓存价格，并可对照 CPA 当前可用模型快速补齐或调整本地 LiteLLM / 手动价格。
- **可用模型聚合查询**：通过当前账号绑定的 CPA API Key 查询可用模型，并关联本地价格信息。
- **CLIProxyAPI / CPAMC 集成**：配置服务地址、管理密钥、usage 实时订阅和本地采集参数，将远端 usage 事件落入本地 SQLite。
- **CPA 快捷入口**：在系统设置填写 CPA 入口地址后，管理中心会提供「CPA 管理」按钮，点击即可在新标签页打开 CPA 管理页面。
- **Codex auth file 巡检**：支持 Cron 调度、额度阈值、只检查不修改、按条件扫描、并发 Worker、优先级规则、账号启停和删除维护。
- **本地优先的数据策略**：默认使用 SQLite 和 `data/` 目录，支持通过 `CPA_HELPER_DATA_DIR` 覆盖运行数据路径。
- **现代化管理界面**：基于 Vue 3、Naive UI、ECharts 和 lucide 图标，支持浅色、暗色和跟随系统主题。

## 截图预览

### 提供商、凭证与请求明细

管理中心的「AI 提供商」和「凭证管理」仅管理员可用，复用系统设置中的 CLIProxyAPI 地址与管理密钥。提供商和认证文件直接保存在已连接的 CPA 中，管理密钥不会发送到浏览器。模型发现与健康检查读取上游模型列表；编辑器中的请求测试会发送一条小型测试请求。

凭证列表支持平台筛选、表格/卡片、上传或粘贴 JSON、配置表单、单项和批量维护、模型及额度查询，不包含 OAuth 登录和额外的健康巡检页。删除共享认证文件时，会列出受影响文件并操作其中全部关联凭证。缺少额度信息时显示待确认；凭证用量仅包含当前保留的请求明细，已归档快照没有凭证维度。

请求明细采用紧凑多行布局，表格上方八项汇总按当前全部筛选结果统计，包含请求、成功/失败、费用和 Token；翻页不会改变汇总。此页的列表和汇总都只包含请求明细，历史快照仍在历史用量中查看。

### 管理端

**历史用量**

管理员可按时间、用户、模型和接口查看全局请求量、Token、费用、趋势和分布。

![历史用量](pictures/历史用量.png)

**请求明细**

管理员可筛选全局请求事件，普通用户可查看自己账号下的请求明细；模型、Token、耗时与费用以紧凑的多行表格呈现。

![请求明细](pictures/请求明细.png)

**用户管理**

管理员可创建或禁用普通用户账号，维护昵称、角色、启停状态，并查看用户维度的今日用量、每月余额和不限时余额。

![用户管理](pictures/用户管理.png)

**模型价格**

查看 CPA 当前可用模型与本地价格库的差异，快速为未定价模型补价，并按当前价格实时估算历史请求费用。

![模型价格](pictures/模型价格.png)

**系统设置**

集中配置 CLIProxyAPI / CPAMC 地址、模型请求地址、管理密钥、实时采集和重试参数、CPA 入口地址。

![系统设置](pictures/系统设置.png)

### 账号巡检

**巡检设置**

配置 Codex auth file 巡检的 Cron 调度、额度阈值、按条件扫描、超时、重试、Worker 数和优先级规则。

![巡检设置](pictures/巡检设置.png)

**账号状态**

查看 auth file 健康状态、额度窗口、账号类型、优先级和最近巡检维护结果。

![账号状态](pictures/账号状态.png)

### 个人视图

**我的账户**

每个用户可查看自己的请求量、Token、费用、趋势、模型使用情况和当前余额状态。

![我的账户](pictures/我的账户.png)

**我的明细**

每个用户可查看自己账号下的请求事件和详情，不与其他用户混在一起。

![我的明细](pictures/我的明细.png)

**API 密钥**

新建时可填写自定义 API KEY，留空则自动生成。编辑时可输入新密钥值，留空保留原值；原有描述和历史用量保持对应，更换成功后请同步更新客户端中的密钥。

当前账号可独立创建和管理自己的 API Key，查看今日请求、Token、费用和余额概览，并对单个 Key 生成请求示例或发起真实请求测试。

![API密钥](pictures/API密钥.png)

**可用模型**

通过绑定的 CPA API Key 查询可用模型，并展示模型可用状态与本地价格信息。

![可用模型](pictures/可用模型.png)

**账户设置**

查看当前登录账号并更新密码。

![账户设置](pictures/账户设置.png)

## 技术栈

- **后端**：Go 标准库 HTTP、SQLite、robfig/cron、modernc.org/sqlite。
- **前端**：Vue 3、Vite、TypeScript、Vue Router、Naive UI、ECharts、lucide-vue-next。
- **运行数据**：默认写入根目录 `data/`，SQLite 数据库位于 `data/db/cpa_helper.sqlite3`。
- **接口风格**：后端统一提供 `/api/*` 接口，前端开发服务器通过 Vite proxy 转发到 `http://127.0.0.1:18317`。

## 目录结构

```text
CPA-Helper/
├── backend/                 # Go 后端项目
│   ├── cmd/cpa-helper/      # 应用入口
│   ├── internal/app/        # 应用组合、路由、业务处理、数据库访问
│   ├── internal/httpserver/ # HTTP server 生命周期与优雅退出
│   ├── internal/platform/   # 外部系统基础设施适配
│   ├── internal/security/   # 密码、Session、API Key 安全工具
│   ├── migrations/          # 内嵌 goose SQLite 迁移
│   ├── go.mod
│   └── go.sum
├── frontend/                # Vue + Vite 前端项目
│   ├── src/                 # 应用、功能模块、共享组件与样式
│   ├── public/              # 静态资源
│   └── package.json         # 前端依赖与脚本
├── pictures/                # README 截图素材
├── docs/                    # 参考文档
├── data/                    # 运行时数据目录，默认不提交
├── VERSION                  # 应用版本号，Docker 标签和前端显示共用
├── README.md
├── README.zh-CN.md
└── LICENSE
```

## 环境要求

- Go 1.25 或更高版本。
- Node.js 20 或更高版本。
- npm。
- 一个可访问的 CLIProxyAPI / CPA 服务。默认地址为 `http://127.0.0.1:8317`。

## 快速开始

### 1. Docker Compose 部署（推荐）

在项目目录使用 `docker-compose.yml`：

```yaml
services:
  cpa-helper:
    build: .
    image: cpa-helper:local
    container_name: cpa-helper
    restart: always
    # 如需改为bridge,需将容器内部端口 18317 映射至主机
    # 程序默认访问地址为 `http://127.0.0.1:18317`
    network_mode: host
    environment:
      - TZ=Asia/Shanghai
    volumes:
      - ./data:/app/data
```

在项目目录构建镜像并启动：

```powershell
docker compose up -d --build
```

访问：

```text
http://127.0.0.1:18317
```

首次访问时，系统会引导创建第一个管理员账号。

### 2. 克隆项目

```powershell
git clone <your-repo-url>
cd CPA-Helper
```

### 3. 启动后端

所有后端命令都在 `backend/` 目录运行：

```powershell
cd backend
go mod download
go run ./cmd/cpa-helper
```

后端可执行文件也提供显式运维子命令：

```powershell
go run ./cmd/cpa-helper migrate  # 只运行数据库迁移并退出
go run ./cmd/cpa-helper serve    # 只在只读启动检查通过后启动服务
go run ./cmd/cpa-helper doctor   # 只运行只读启动检查并退出
```

不带子命令运行是面向用户的默认启动路径：先迁移数据库，再执行就绪检查，然后启动服务。

如需本地编译二进制，输出到已忽略的 `backend/bin/`：

```powershell
go build -o bin/cpa-helper.exe ./cmd/cpa-helper
```

后端健康检查：

```powershell
curl http://127.0.0.1:18317/api/health
```

预期返回：

```json
{"status":"ok"}
```

### 4. 启动前端开发服务器

新开一个终端，在 `frontend/` 目录运行：

```powershell
cd frontend
npm install
npm run dev
```

如果本机已经有正式后端占用 `18317`，可以把测试后端启动到其他端口，并让 Vite 代理到测试后端：

```powershell
$env:CPA_HELPER_PROXY_TARGET="http://127.0.0.1:18318"
npm run dev -- --host 127.0.0.1 --port 5174 --strictPort
```

打开浏览器访问：

```text
http://127.0.0.1:5173
```

首次访问时，系统会引导创建第一个管理员账号。

### 5. 单服务预览或部署

如果希望由 Go 后端托管前端静态文件，先构建前端：

```powershell
cd frontend
npm install
npm run build
```

然后启动后端：

```powershell
cd ../backend
go run ./cmd/cpa-helper
```

访问：

```text
http://127.0.0.1:18317
```

后端会在 `frontend/dist` 存在时托管构建后的单页应用。

## 配置说明

### CLIProxyAPI / CPAMC

进入“系统设置”页面后配置：

- **CLIProxyAPI / CPAMC 地址**：默认 `http://127.0.0.1:8317`。
- **模型请求地址**：只用于 API 密钥页“请求测试”生成 Base URL、接口 URL 和示例；不影响采集地址、管理密钥或后端同步逻辑。
- **管理密钥**：用于访问 CLIProxyAPI Management API。
- **开启实时采集**：通过 CPA 同端口的 RESP 鉴权订阅用量广播，不弹出共享队列。每条事件先写入私有本地待处理目录，再写入 SQLite；入库失败会重试，重启后继续处理。CPA 必须支持 `SUBSCRIBE`，不支持时明确报错，不退回破坏性轮询。
- **重试间隔**：控制连接失败及入库失败的重试时间。关闭采集会暂停接收新事件及处理待入库事件。广播在断线期间不提供回放；本地待处理目录保护已收到的记录，断线缺口需从既有历史库恢复。
- **CPA 入口地址**：管理中心「CPA 管理」按钮的跳转目标，建议填写浏览器可直接打开的 CPA 管理页面地址；留空时点击按钮会提示先到系统设置填写。

### 用户余额

- 所有现有用户和新建用户默认“不限制余额”。
- 管理员可在“用户管理”里关闭不限制开关，并设置每月余额与不限时余额；两个数值默认 `0`，且不能留空。
- 首次设置余额不会追溯历史 usage，只有后续新采集入库的 usage 会参与扣费。
- 余额扣费使用当前模型价格估算的 USD 金额，顺序固定为先扣每月余额，不足部分再扣不限时余额。
- 当两类余额都不可用或耗尽时，系统会从 CPA 远端移除该用户本地绑定的 API Key，但不会禁用该用户登录账号；用户仍可登录查看原因。
- 每月余额按 `Asia/Shanghai` 自然月重置。进入新月份、管理员补充余额或重新打开不限制余额后，仅因余额耗尽暂停的 Key 会自动恢复。
- 未定价的 usage 不扣余额，但会记录未定价事件，并在管理员和用户自己的余额状态里提示。

### API Key 固定限额

- 管理员和密钥所属用户均可设置每把 Key 的累计美元限额，留空为不限额，`0` 立即暂停；限额不按月重置。
- 从首次设置限额后的新采集用量开始累计。提高、降低或取消限额、更换密钥值，以及明细归档和重启，均保留已用金额；取消限额后继续累计。
- 达到限额只从 CPA 移除对应 Key。提高或取消限额后，只有用户已启用且总余额可用时才恢复；恢复用户余额不会恢复仍已耗尽的 Key。
- 扣费使用计费时的模型价格并固定保存，未定价记录只累计未定价数量。CPA-Helper 收到用量后才扣费，进行中的并发请求可能超额；远端同步失败会显示状态，并由后台每 30 秒重试。

### 长上下文与 Fast 定价

- 每个模型可设置一组长上下文价格和一组 Fast 价格，均在原有模型价格表保存，无额外模式表。
- 输入 Token（含缓存）严格超过配置阈值时，整次请求采用长上下文价格；否则，已启用 Fast 且有效 `service_tier` 为 `fast` 或 `priority` 时采用 Fast 价格。两组价格不叠加。
- 各项价格留空继承基础价，显式 `0` 表示免费。Fast 未启用、长上下文阈值未设置时继续使用基础价。
- 服务层级识别规则：Codex 优先请求层级，其他执行器优先响应层级。原始层级保留在请求的 `raw_json` 中。
- 明细按当前配置展示费用；已归档快照及已写入的用户、密钥扣费不重算。历史迁移标记回填不触发新扣费。

### 模型价格与请求测试

- “模型价格”页会同时展示 CPA 当前可用模型和本地价格库记录，方便发现未定价模型。
- 所有模型（包括图片模型）统一按 USD / 百万 Token 维护输入、输出、缓存读、缓存写价格。图片请求使用汇总 Token 计算，不拆分文本与图像模态单价；已有快照的冻结费用和既有扣费流水保持不变。
- 历史用量页面会按当前价格实时重算展示费用；已经写入的余额扣费流水保留当时计算出的金额，不会因后续改价回算。
- 价格同步仅处理 CPA 当前可用模型，按 models.dev → LiteLLM → OpenRouter 顺序补价并保留手动价格；无法访问价格源时可在模型价格页配置同步代理。
- API 密钥页每个 Key 都提供“请求测试”，弹窗会展示 Base URL、接口 URL、鉴权 Header、curl 示例，并可真实发送一次测试请求。
- 请求测试支持 Chat Completions、Responses 和 Claude Messages 三种接口格式，示例和测试请求会随选择自动切换。

### 数据目录

默认运行数据目录：

```text
data/
```

默认 SQLite 数据库：

```text
data/db/cpa_helper.sqlite3
```

可以通过环境变量覆盖运行数据目录：

```powershell
$env:CPA_HELPER_DATA_DIR="<your-data-dir>"
```

然后再启动后端服务。

### 账号巡检

“巡检设置”页面用于维护 Codex auth file：

- Cron 表达式决定自动巡检周期。
- 额度阈值决定何时降级或恢复账号优先级。
- “只检查不修改”开启时只记录计划操作，不会禁用账号或调整优先级。
- 按条件扫描会对比本地已记录账号与 CPA 当前账号列表：本地缺少的账号会先请求一次额度并记录，本地多出的账号会移除。
- 优先级规则按账号类型控制默认调度权重。
- “账号状态”页面可查看健康、额度、最近巡检、启停状态和手动优先级。

## 开发与检查

### 本地隔离测试

如果本机已经运行正式服务，测试时不要复用正式端口和真实数据目录。建议后端使用临时端口和临时数据目录：

```powershell
cd backend
$env:CPA_HELPER_ADDR=":18318"
$env:CPA_HELPER_DATA_DIR="$env:TEMP\cpa-helper-test-data"
go run ./cmd/cpa-helper
```

前端测试服务使用独立端口，并把 Vite 代理指向测试后端：

```powershell
cd frontend
$env:CPA_HELPER_PROXY_TARGET="http://127.0.0.1:18318"
npm run dev -- --host 127.0.0.1 --port 5174 --strictPort
```

自动化验证默认不要使用真实 CPA 地址和真实管理密钥。涉及自动巡检、账号启停、优先级调整或删除操作时，应使用假的 CLIProxyAPI / CPAMC 测试替身，并优先开启“只检查不修改”；只有明确确认风险后才连接真实 CPA。

### 版本管理

项目版本统一写在根目录 `VERSION` 文件中，例如 `0.1.0`。前端构建读取同一个文件并显示为 `v0.1.0`，发布流程使用当前仓库的容器镜像空间。

后端：

```powershell
cd backend
go fmt ./...
go test ./...
```

前端：

```powershell
cd frontend
npm run lint
npm run build
```

数据库结构：

```powershell
cd backend
go test ./...
```

Go 后端可执行文件提供 `migrate`、`serve` 和 `doctor` 子命令。不带子命令的默认启动路径会先运行内嵌 goose SQLite 迁移再启动服务；`serve` 只执行只读启动检查，数据库缺失或版本落后时会直接失败。迁移文件位于 `backend/migrations/`，不再需要 Alembic。
Docker 升级时只需要继续挂载旧的 `data/db/cpa_helper.sqlite3`；迁移逻辑已经随 Go 二进制打包，不会读取旧源码目录。

## 贡献

欢迎提交 Issue 和 Pull Request。建议在提交前完成以下检查：

- 后端通过 `go fmt ./...` 和 `go test ./...`。
- 前端通过 `npm run lint` 和 `npm run build`。
- 涉及关系型数据库结构变化时，同步新增或更新 `backend/migrations/` 下的 goose 迁移。
- 不提交本地运行数据、虚拟环境、构建产物或密钥。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。

### 请求明细保留与用量快照

系统设置中的“请求明细”卡片支持保留 7、14、30 天明细，默认 7 天；每日快照时间默认 02:00，使用应用的 UTC+8 时区。每次将当天 00:00 之前的调用汇总为快照，已统计的调用不再重复合并，晚到历史调用自动补入已建立的日期快照。明细独立保存，到执行日 00:00 减去保留天数后删除：例如 11 月 17 日保留 7 天时，删除早于 11 月 10 日 00:00 的明细。服务启动时在后台补跑错过的计划。

快照唯一分组为日期、用户、密钥哈希、供应商、模型、端点，保存成功/失败请求数、Token、未计价请求数、TTFT 总和及有效样本数。密钥描述只是标签，改名不会新增分组，也不会丢失旧描述的统计。费用在生成快照时固化；请求明细继续按当前价格显示。管理员点击“刷新快照”时，按当前价格重新汇总明细仍完整的历史日期；明细已删除的旧快照保持不变，今天仍使用实时明细。刷新不触发用户或密钥扣费。

历史总计、趋势、用户/密钥/模型排行、供应商/端点分布和用户管理累计统计使用快照与尚未纳入快照的明细，已纳入快照但仍保留的明细不会重复计入。查询历史快照时，旧日期部分按完整自然日对齐，页面显示实际范围；明细列表不把快照伪装成单次请求。来源、请求 ID 的筛选/分布及依赖来源账户的 Keeper 用量窗口仅能使用保留的明细，无法从快照恢复。

生成快照与明细删除彼此独立；删除时仅补齐尚未快照的统计，并保存扣费审计汇总、凭证累计及去重标记，再删除对应用户流水与明细，不改变用户余额。未完成扣费的记录会暂留；轻量请求去重标识长期保留，防止旧请求重放重复入库或扣费。归档释放的 SQLite 页可供后续写入复用；延长保留时间不会恢复已归档明细。

已有五维快照升级后保留全部统计，端点记为空（未知）；此前已经删除的请求明细无法重新还原端点。
