<div align="center">
  <img src="frontend/public/logo.png" alt="CPA-Helper Logo" width="104" height="104" />
  <h1>CPA-Helper</h1>
  <p><strong>A local self-hosted multi-user admin panel for CLIProxyAPI</strong></p>
  <p>Usage analytics · Request tracing · User balances · API key management · Model pricing maintenance · Codex auth file inspection</p>
  <p>
    <strong>English</strong>
    <span> · </span>
    <a href="README.zh-CN.md">中文</a>
  </p>
  <p>
    <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white" alt="Go 1.25+" /></a>
    <a href="https://vuejs.org/"><img src="https://img.shields.io/badge/Vue-3.5+-42b883?logo=vuedotjs&logoColor=white" alt="Vue 3.5+" /></a>
    <a href="https://vitejs.dev/"><img src="https://img.shields.io/badge/Vite-5.4+-646cff?logo=vite&logoColor=white" alt="Vite 5.4+" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-yellow.svg" alt="MIT License" /></a>
  </p>
</div>

---

CPA-Helper is a local self-hosted multi-user administration panel for CLIProxyAPI / CPA users. It centralizes usage analytics, request records, user accounts, API keys, model pricing, available models and Codex auth file inspection.

It separates API keys and usage data by user: each user can create and manage their own keys and inspect their own requests, tokens and cost statistics, while administrators can create or disable regular accounts and review global plus per-user usage. It is built with Go, SQLite, Vue 3 and Vite, with runtime data stored in the root-level `data/` directory by default.

For clarity, model requests initiated by an Agent are still sent directly from that Agent to CPA. CPA-Helper does not proxy or relay those requests; it only calls CPA management-style interfaces such as the usage queue, API key creation and deletion, and credential management for usage views, key management and credential maintenance.

## Table of Contents

- [Features](#features)
- [Screenshots](#screenshots)
- [Tech Stack](#tech-stack)
- [Project Structure](#project-structure)
- [Requirements](#requirements)
- [Quick Start](#quick-start)
- [Configuration](#configuration)
- [Development and Checks](#development-and-checks)
- [Contributing](#contributing)
- [License](#license)

## Features

- **Usage analytics and cost estimation**: Track requests, tokens, success rate, latency, model distribution and estimated cost from global, per-user and current-account views.
- **Request record tracing**: Admins can filter global request events by time, user, API key description, provider, model, endpoint and failure state; regular users inspect only their own account records.
- **AI provider management**: Admins can maintain provider configuration, models, keys and priorities in the connected CPA, discover models and run health checks.
- **Credential list**: Admins can browse credentials by provider, import/export auth files, inspect quota and perform individual or batch maintenance.
- **User and permission management**: Provide administrator and regular-user views; admins can create or disable regular accounts and manage nicknames, login accounts, passwords and roles.
- **User balances and automatic key pause**: Users are unlimited by default; admins can configure monthly balance and lifetime balance, usage is priced in USD with current model prices, monthly balance is consumed first, and exhausted users only have their CPA API keys paused.
- **API key lifecycle management**: Each user can independently create, edit, copy and delete their own API keys and synchronize them to CPA, with usage counted per user and per-key request guidance plus live request testing.
- **Model pricing maintenance**: Maintain input, output and cache prices in USD per million tokens for every model, including image models, with CPA model comparison for quickly filling LiteLLM / manual prices.
- **Available model aggregation**: Query available models through the current account's bound CPA API keys and enrich them with local pricing data.
- **CLIProxyAPI / CPAMC integration**: Configure the service URL, management key, usage subscription and local collector options to persist remote usage events into SQLite.
- **CPA shortcut**: After filling in the CPA entry URL in System Settings, Admin Center shows a "CPA Admin" button that opens the CPA management page in a new tab.
- **Codex auth file inspection**: Support Cron scheduling, quota thresholds, check-only mode, conditional scanning, concurrent workers, priority rules, account enable/disable and deletion.
- **Local-first data storage**: Use SQLite and the `data/` directory by default, with `CPA_HELPER_DATA_DIR` available for overriding the runtime data path.
- **Modern admin interface**: Built with Vue 3, Naive UI, ECharts and lucide icons, with light, dark and system theme modes.

## Screenshots

### Providers, credentials and request records

Admin Center provides administrator-only AI Providers and Credentials pages using the CLIProxyAPI URL and management key from System Settings. Configuration and auth files stay in the connected CPA; its management key never reaches the browser. Model discovery and health checks read upstream model lists; the editor's request test sends a small inference request.

The credential list supports provider filters, table/cards, file or pasted JSON import, configuration forms, individual/batch maintenance, models and quota. It does not include OAuth login or another health inspection page. Deleting a shared auth file identifies the affected files and includes all credentials derived from them. Missing quota evidence stays unconfirmed. Credential usage only includes retained request details because archived snapshots have no credential dimension.

Request records use compact multiline cells and eight summary cards for the complete filtered result, including calls, success/failure, cost and tokens. Changing pages does not change the summary. Both the list and its summary exclude snapshots; archived usage remains available in Usage History.

### Admin

**Usage dashboard**

Admins can inspect global request volume, tokens, cost, trends and distributions by time range, user, model and endpoint.

![Usage dashboard](pictures/历史用量.png)

**Request records**

Admins can filter global request events, while regular users inspect records scoped to their own account. Compact multiline rows present models, tokens, duration and cost.

![Request records](pictures/请求明细.png)

**User management**

Admins can create or disable regular accounts, manage nicknames, roles and enabled status, and review per-user daily usage, monthly balance and lifetime balance.

![User management](pictures/用户管理.png)

**Model pricing**

Compare CPA's currently available models with the local price catalog, quickly price missing models, and recalculate historical request costs using the latest configured prices.

![Model pricing](pictures/模型价格.png)

**System settings**

Configure the CLIProxyAPI / CPAMC endpoint, model request URL, management key, realtime collector and retry options, the CPA entry URL.

![System settings](pictures/系统设置.png)

### Account Inspection

**Inspection settings**

Configure Codex auth file inspection with Cron schedules, quota thresholds, conditional scanning, timeouts, retries, worker count and priority rules.

![Inspection settings](pictures/巡检设置.png)

**Account status**

Review auth file health, quota windows, account types, priorities and the latest inspection actions.

![Account status](pictures/账号状态.png)

### Account Views

**My usage**

Each user can review their own requests, tokens, costs, trends, model usage and current balance state.

![My usage](pictures/我的账户.png)

**My records**

Each user can inspect request events and details scoped to their own account, separated from other users.

![My records](pictures/我的明细.png)

**API keys**

Enter a custom API key when creating a key, or leave it blank to generate one. When editing, enter a replacement key or leave it blank to keep the current value. The description and historical usage remain associated with the account; update your clients after replacing a key.

Each account can independently create and manage its own API keys, review daily request, token, cost and balance summaries, and generate examples or run a live test request for each key.

![API keys](pictures/API密钥.png)

**Available models**

Query available models through bound CPA API keys and display availability plus local pricing information.

![Available models](pictures/可用模型.png)

**Account settings**

View the current signed-in account and update the password.

![Account settings](pictures/账户设置.png)

## Tech Stack

- **Backend**: Go standard-library HTTP server, SQLite, robfig/cron and modernc.org/sqlite.
- **Frontend**: Vue 3, Vite, TypeScript, Vue Router, Naive UI, ECharts and lucide-vue-next.
- **Runtime data**: Stored in root-level `data/` by default; the SQLite database is `data/db/cpa_helper.sqlite3`.
- **API shape**: The backend exposes `/api/*`; the Vite development server proxies API calls to `http://127.0.0.1:18317`.

## Project Structure

```text
CPA-Helper/
├── backend/                 # Go backend project
│   ├── cmd/cpa-helper/      # Application entrypoint
│   ├── internal/app/        # App composition, routes, business logic and database access
│   ├── internal/httpserver/ # HTTP server lifecycle and graceful shutdown
│   ├── internal/platform/   # External-system infrastructure adapters
│   ├── internal/security/   # Password, session and API-key security helpers
│   ├── migrations/          # Embedded goose SQLite migrations
│   ├── go.mod
│   └── go.sum
├── frontend/                # Vue + Vite frontend project
│   ├── src/                 # App, feature modules, shared utilities and styles
│   ├── public/              # Static assets
│   └── package.json         # Frontend dependencies and scripts
├── pictures/                # README screenshots
├── docs/                    # Reference documentation
├── data/                    # Runtime data, ignored by Git by default
├── VERSION                  # Shared app version for Docker tags and frontend display
├── README.md
├── README.zh-CN.md
└── LICENSE
```

## Requirements

- Go 1.25 or newer.
- Node.js 20 or newer.
- npm.
- An accessible CLIProxyAPI / CPA service. The default URL is `http://127.0.0.1:8317`.

## Quick Start

### 1. Docker Compose deployment (recommended)

Use `docker-compose.yml` in the project directory:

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

Build the image from this checkout and start the service:

```powershell
docker compose up -d --build
```

Open:

```text
http://127.0.0.1:18317
```

On first visit, the application guides you through creating the first administrator account.

### 2. Clone the repository

```powershell
git clone <your-repo-url>
cd CPA-Helper
```

### 3. Start the backend

Run all backend commands from `backend/`:

```powershell
cd backend
go mod download
go run ./cmd/cpa-helper
```

The binary also exposes explicit operational subcommands:

```powershell
go run ./cmd/cpa-helper migrate  # run database migrations and exit
go run ./cmd/cpa-helper serve    # start only after read-only startup checks pass
go run ./cmd/cpa-helper doctor   # run read-only startup checks and exit
```

Running without a subcommand is the user-facing startup path: it runs migrations,
checks readiness, and then starts the service.

For a local binary build, write the output to the ignored `backend/bin/` directory:

```powershell
go build -o bin/cpa-helper.exe ./cmd/cpa-helper
```

Health check:

```powershell
curl http://127.0.0.1:18317/api/health
```

Expected response:

```json
{"status":"ok"}
```

### 4. Start the frontend development server

Open a new terminal and run from `frontend/`:

```powershell
cd frontend
npm install
npm run dev
```

If a normal backend is already using `18317`, start the test backend on another
port and point the Vite proxy to it:

```powershell
$env:CPA_HELPER_PROXY_TARGET="http://127.0.0.1:18318"
npm run dev -- --host 127.0.0.1 --port 5174 --strictPort
```

Open:

```text
http://127.0.0.1:5173
```

On first visit, the application guides you through creating the first administrator account.

### 5. Single-service preview or deployment

To let the Go backend serve the frontend static files, build the frontend first:

```powershell
cd frontend
npm install
npm run build
```

Then start the backend:

```powershell
cd ../backend
go run ./cmd/cpa-helper
```

Open:

```text
http://127.0.0.1:18317
```

When `frontend/dist` exists, the backend serves the built single-page application.

## Configuration

### CLIProxyAPI / CPAMC

Use the System Settings page to configure:

- **CLIProxyAPI / CPAMC URL**: defaults to `http://127.0.0.1:8317`.
- **Model request URL**: used only by the API Keys page request-test dialog to generate the Base URL, endpoint URL and examples; it does not affect collection, the management key or backend synchronization.
- **Management key**: used to access the CLIProxyAPI Management API.
- **Enable realtime collector**: subscribes to CPA usage broadcasts through authenticated RESP on the CPA port. It does not pop the shared queue. Each event is persisted in a private local inbox before SQLite insertion; failures are retried and pending events survive restarts. CPA must support `SUBSCRIBE`; unsupported servers report an error instead of falling back to destructive polling.
- **Retry interval**: controls failed connection and database-write retry timing. Disabling collection pauses both incoming events and pending-event processing. Broadcasts have no disconnected-client replay; the local inbox protects events already received, and missed intervals require recovery from an existing archive.
- **CPA entry URL**: the target of the "CPA Admin" button in Admin Center. Use a CPA management page your browser can open directly; when empty, clicking the button asks you to configure it first.

### User Balances

- Existing users and newly created users are unlimited by default.
- Admins can disable the unlimited toggle in User Management and then set monthly balance plus lifetime balance; both numeric fields default to `0` and cannot be left blank.
- Initial balance setup does not retroactively charge historical usage; only newly collected usage after setup participates in balance deduction.
- Balance consumption uses the USD amount estimated from current model prices. The fixed order is monthly balance first, then lifetime balance for any overflow.
- When both balances are unavailable or exhausted, CPA-Helper removes that user's locally bound API keys from CPA, but it does not disable the login account. The user can still sign in and view the reason.
- Monthly balance resets by the `Asia/Shanghai` calendar month. Entering a new month, adding balance or switching the user back to unlimited automatically restores keys that were paused only because of balance exhaustion.
- Unpriced usage does not consume balance, but CPA-Helper records it as an unpriced balance event and surfaces the warning to admins and the affected user.

### Per-Key Fixed Limits

- Admins and key owners can set a cumulative USD limit for each key. Blank means unlimited; `0` pauses immediately. Limits do not reset monthly.
- Tracking starts with newly ingested usage after the first limit is set. Editing or removing a limit, rotating the key, archiving request details and restarting preserve the used amount. Tracking continues after a limit is removed.
- Reaching the limit removes only that key from CPA. Increasing or removing a limit restores it only while its user is enabled and has available total balance. Restoring user balance does not restore a key whose own limit is exhausted.
- Charges freeze the model price at calculation time; unpriced records increment a separate count. Billing happens after CPA-Helper receives usage, so concurrent requests may exceed the limit. Failed remote synchronization is shown in key status and retried every 30 seconds.

### Long Context and Fast Pricing

- Each model has one fixed long-context rate set and one Fast rate set, stored as additional columns in the existing price table.
- Input tokens including cache must strictly exceed the configured threshold for the long-context rates to apply to the entire request. Otherwise, enabled Fast rates apply to effective service tiers `fast` or `priority`. The two modes never stack.
- Blank rates inherit base rates; explicit `0` means free. Unconfigured modes leave base pricing unchanged.
- Codex prefers the requested service tier; other executors prefer the reported tier. Original tier telemetry remains in request `raw_json`.
- Detail costs use current configuration. Archived snapshots and existing user/key charges stay frozen. Historical metadata backfills do not charge again.

### Model Pricing and Request Testing

- The Model Pricing page shows CPA's currently available models alongside the local price catalog so missing prices are easy to find.
- All models, including image models, use input, output, cache read and cache write prices in USD per million tokens. Image requests use the same aggregate Token calculation; text/image modality rates are not split. Existing frozen snapshot costs and prior quota charges remain unchanged.
- Usage-history pages recalculate displayed costs with the current price catalog; already written balance charge records keep the amount calculated at the time and are not retroactively repriced.
- Price synchronization only processes models currently available from CPA, using models.dev → LiteLLM → OpenRouter while preserving manual prices. Configure the sync proxy on the Model Pricing page if a price source is unreachable.
- Each API key row includes Request Test, which shows the Base URL, endpoint URL, auth header and curl example, and can send one real test request.
- Request testing supports Chat Completions, Responses and Claude Messages formats. The examples and test payload switch with the selected format.

### Data Directory

Default runtime data directory:

```text
data/
```

Default SQLite database:

```text
data/db/cpa_helper.sqlite3
```

Override the runtime data directory with:

```powershell
$env:CPA_HELPER_DATA_DIR="<your-data-dir>"
```

Then start the backend service.

### Account Inspection

The Inspection Settings page manages Codex auth files:

- Cron expressions define the automatic inspection schedule.
- Quota thresholds decide when account priority should be degraded or restored.
- Check-only mode records planned actions without disabling accounts or changing priorities.
- Conditional scanning compares locally recorded accounts with the current CPA account list: accounts missing locally are queried once for quota and recorded, while accounts no longer present in CPA are removed locally.
- Priority rules define default scheduling weights by account type.
- The Account Status page shows health, quota, latest inspection, enabled state and manual priority.

## Development and Checks

### Isolated Local Testing

If a normal service is already running locally, do not reuse its ports or real
data directory for tests. Start the backend with a temporary port and data
directory:

```powershell
cd backend
$env:CPA_HELPER_ADDR=":18318"
$env:CPA_HELPER_DATA_DIR="$env:TEMP\cpa-helper-test-data"
go run ./cmd/cpa-helper
```

Run the frontend test server on a separate port and point the Vite proxy at the
test backend:

```powershell
cd frontend
$env:CPA_HELPER_PROXY_TARGET="http://127.0.0.1:18318"
npm run dev -- --host 127.0.0.1 --port 5174 --strictPort
```

Automated validation should not use a real CPA URL or real management key by
default. For account inspection, enable/disable, priority changes, or deletion
flows, use a fake CLIProxyAPI / CPAMC test double and prefer check-only mode;
connect to real CPA only after the risk is explicitly accepted.

### Version Management

The project version is stored in the root `VERSION` file, for example `0.1.0`.
The frontend build reads the same file and displays it as `v0.1.0`. Release automation uses the current repository’s container registry.

Backend:

```powershell
cd backend
go fmt ./...
go test ./...
```

Frontend:

```powershell
cd frontend
npm run lint
npm run build
```

Database schema:

```powershell
cd backend
go test ./...
```

The Go backend executable provides `migrate`, `serve`, and `doctor` subcommands. The default no-subcommand startup path runs embedded goose SQLite migrations before serving; `serve` performs read-only startup checks and fails if the database is missing or behind. Migration files live in `backend/migrations/`, and Alembic is no longer required.
For Docker upgrades, keep mounting the existing `data/db/cpa_helper.sqlite3`; migration logic is packaged into the Go binary and does not read the old source tree.

## Contributing

Issues and pull requests are welcome. Before submitting changes, please check:

- Backend passes `go fmt ./...` and `go test ./...`.
- Frontend passes `npm run lint` and `npm run build`.
- Relational schema changes add or update goose migrations under `backend/migrations/`.
- Local runtime data, virtual environments, build outputs and secrets are not committed.

## License

This project is open-sourced under the [MIT License](LICENSE).

### Request retention and daily usage snapshots

The Request Details card in System Settings retains 7, 14, or 30 days of details (default: 7). Daily snapshots run at a configurable time (default: 02:00, UTC+8), covering calls before the current midnight. Covered requests are skipped; late historical calls update existing date snapshots. Detail deletion is independent, using execution-day midnight minus retention days. A November 17 run with 7-day retention deletes details before November 10 at 00:00. Startup catches up missed schedules in the background.

Snapshots have exactly six grouping dimensions: date, user, API key hash, provider, model, and endpoint. They retain successful/failed request counts, token totals, unpriced counts, and TTFT sums/sample counts. Mutable key descriptions remain labels with their historical statistics, not additional grouping keys. Snapshot costs are frozen when built, while request details continue to show current prices. The administrator’s Refresh snapshots action rebuilds historical days whose details remain complete using current prices, preserves older snapshots whose details have been deleted, and leaves today live. It never charges balances or key limits again.

Totals, trends, user/key/model rankings, provider/endpoint distributions, and user-management totals combine snapshots with uncovered details. Covered details remain available but never contribute twice. Archived date ranges align to complete calendar days and the UI shows the effective range. Snapshots never appear as fabricated individual requests. Source/request-ID filters and distributions, and Keeper windows requiring source-account attribution, only cover retained details.

Snapshot creation and detail deletion are independent. Deletion only fills missing statistics, retains aggregated billing audits, credential totals and replay tombstones, then deletes the corresponding user charge rows and details without changing balances. Requests with incomplete billing remain in place. Small replay tombstones are retained to prevent duplicate ingestion or billing after archival. Freed SQLite pages are reused by later writes; increasing retention cannot restore archived details.

Existing five-dimensional snapshots retain all totals after upgrade, with an empty (unknown) endpoint. Endpoints cannot be reconstructed from previously deleted request details.
