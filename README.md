<div align="center">
  <img src="frontend/public/logo.svg" alt="CPA-Pool Logo" width="96" height="96" />
  <h1>CPA-Pool</h1>
  <p><strong>Multi-user Resource Pool, Plan Budgeting &amp; Isolated Routing Panel for CLIProxyAPI</strong></p>
  <p>
    <strong>English</strong>
    <span> · </span>
    <a href="README.zh-CN.md">简体中文</a>
  </p>
</div>

---

**CPA-Pool** is a self-hosted multi-user administration and quota allocation panel built for **CLIProxyAPI (CPA)**. It brings all credentials and AI providers managed by CPA into a single resource pool, lets administrators allocate budgets through plans, and isolates routing per user inside CPA.

> **How it works**: Client and agent inference requests go directly to CPA. CPA-Pool never proxies model requests and does not handle upstream OAuth logins—it focuses strictly on resource allocation, plan budgeting, usage analytics, and day-to-day maintenance.

---

## Features

### Plan Mode & Quota Allocation
- **Bind Any Credential or AI Provider**: Each plan binds one upstream credential (Codex, Claude, Antigravity, Kimi, xAI, Devin, Meta, and more) or one AI provider (OpenAI-compatible and API-key providers).
- **Split Credentials by Share**: Share a single credential across multiple plans (for example, allocating 98% directly). If enabled plans on the same credential add up to more than 100%, the plan editor warns and asks for confirmation.
- **Dynamic Window Forecasting & Fixed Budgets**: Estimate each upstream quota window's cycle total `T` (spent + estimated remaining) once on the credential side via the backend state machine and sync it everywhere—credential cards show `T` directly and each plan takes `T × share` with no hidden safety buffer (falling back to a configured baseline when `T` is unavailable), or use a fixed total budget.
- **Flexible Cycle Modes**: Follow upstream resource window resets automatically, repeat on a fixed cycle duration, or run for a one-time date range.
- **Clear Member Allocation**: Choose either percentage-based or fixed-balance member allocation per plan, with automatic cycle resets and full activity logs.

### Key Permissions & Routing Isolation
- **One Key for All Assigned Plans**: User API keys are not locked to a single plan—every key automatically accesses all active plans assigned to that user.
- **Strict Isolation**: The companion `cpa-pool-router` plugin restricts each request to credentials and providers belonging to the caller's eligible plans. When one plan is exhausted, only that plan is paused without affecting other plans or leaking into unauthorized credentials.
- **Block Unbound Keys by Default**: CPA API keys that are not bound to a user are rejected by default, with an optional toggle for administrators.
- **Per-Key Caps & Live Request Testing**: Users can create, rotate, edit, and delete their own API keys, set optional cumulative spending caps per key, and test model requests directly in the UI.

### Credential & AI Provider Management
- **Centralized Credential Maintenance**: Filter by provider, switch between table and card views, import JSON credentials, edit configurations, toggle status, manage priorities, notes, excluded model rules, token refreshes, subscription badges, and quota windows.
- **Lifetime Credential Usage & Reset Credits**: Track cumulative usage across detail retention periods, view Codex USD credits and available reset counts, and perform confirmed quota resets with routing cooldown clearing.
- **Full AI Provider Configuration**: Create, update, and remove CPA AI provider entries, probe upstream models, and browse aggregated available models.

### Multi-Provider Account Inspection
- **Automatic Disable & Recovery**: Periodically inspect supported accounts (such as Codex, Claude, and Kimi) against global or per-credential thresholds—automatically disabling accounts when remaining quota drops too low and re-enabling them after window recovery.
- **Safe Ownership Tracking**: Distinguishes auto-disabled accounts from manually disabled ones, pauses automation on external manual edits, and keeps full status and event history.

### Usage Analytics, Request Tracing & Model Pricing
- **Admin & Personal Dashboards**: Monitor total requests, tokens, estimated cost, success rate, latency, and recent 30-minute load with trend charts and rankings by user, key, model, and provider.
- **Request Details & Failure Diagnostics**: Filter requests by time range, user, key, provider, model, endpoint, source, and failure status, with credential aliases, full-filter summaries, and copyable failure detail popovers.
- **Flexible Model Pricing**: Maintain per-million-token input, output, cache read/write, Long Context, and Fast rates, with one-click public price catalog sync that preserves custom overrides.
- **Bilingual UI & Themes**: Switch between English and Simplified Chinese with light, dark, and system theme modes.

---

## Quick Start

### Start with Docker Compose

```bash
docker compose up -d --build
```

Then open `http://127.0.0.1:18317`:
1. Create the initial admin account.
2. Enter your CLIProxyAPI URL and management key in **System Settings**.
3. Open **Plan Management**, click **Sync Pool**, and create your plans.
4. Copy the `cpa-pool-router` snippet from **Plan Management → Router Plugin** into CPA's configuration.

---

## Documentation

- Plan Mode handbook: [docs/plan-mode.md](docs/plan-mode.md)
- Deployment, plugin setup & operations: [docs/deployment.md](docs/deployment.md)
- Lifetime credential usage & resets: [docs/credential-usage.md](docs/credential-usage.md)
- System architecture & design: [docs/architecture.md](docs/architecture.md)
- Backend guide: [backend/README.md](backend/README.md)
- Router plugin guide: [cpa-pool-router/README.md](cpa-pool-router/README.md)
- CLIProxyAPI API reference: [docs/cliproxyapi-api-reference.md](docs/cliproxyapi-api-reference.md)

---

## Acknowledgments & License

Thanks to [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) for providing the proxy and plugin foundation. Thanks to [walkingddd/CPA-Helper](https://github.com/walkingddd/CPA-Helper) for laying the early groundwork in multi-user and usage management. Thanks also to [seakee/CPA-Manager-Plus](https://github.com/seakee/CPA-Manager-Plus) for helpful inspiration on provider and credential workflows. This project is open-sourced under the [MIT License](LICENSE).
