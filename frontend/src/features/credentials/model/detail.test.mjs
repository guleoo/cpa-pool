// Executes the actual Helper adapters around the ported Plus detail model.
import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
const require = createRequire(import.meta.url)
const { build } = require('esbuild')
const dir = new URL('./', import.meta.url)
const result = await build({
  stdin: {
    contents: `export { credentialHealth } from ${JSON.stringify(fileURLToPath(new URL('credentialHealth.ts', dir)))}; export {getQuotaResetRemainingDuration} from ${JSON.stringify(fileURLToPath(new URL('quotaResetPresentation.ts', dir)))}; export {buildAccountDetailViewModel,timestamp} from ${JSON.stringify(fileURLToPath(new URL('accountDetailViewModel.ts', dir)))};`,
    resolveDir: fileURLToPath(dir),
  },
  bundle: true,
  write: false,
  format: 'esm',
  platform: 'node',
})
const {
  credentialHealth,
  buildAccountDetailViewModel,
  timestamp,
  getQuotaResetRemainingDuration,
} = await import(
  `data:text/javascript;base64,${Buffer.from(result.outputFiles[0].text).toString('base64')}`
)
const now = Date.now()
const item = {
  id: 'credential-a',
  name: 'a@example.com.json',
  account: 'a@example.com',
  auth_index: 'auth-a',
  provider: 'codex',
  disabled: false,
  status: '',
  status_message: '',
  created: '',
  file_count: 1,
  note: '',
  priority: 0,
  plan: 'team',
  stats: {
    requests: 10,
    failed: 2,
    tokens: 900,
    input_tokens: 500,
    output_tokens: 300,
    cached_tokens: 100,
    cost: 1.234,
    unpriced: 0,
    first: new Date(now - 3600000).toISOString(),
    latest: new Date(now - 1000).toISOString(),
    recent: [],
  },
}
assert.equal(
  credentialHealth(item).status,
  'unknown',
  'enabled alone is not healthy',
)
for (const status of [
  'active',
  'success',
  'ok',
  'ready',
  'healthy',
  'available',
]) {
  assert.equal(
    credentialHealth({
      ...item,
      status,
      status_message: 'Everything is working',
    }).status,
    'available',
  )
}
assert.equal(
  credentialHealth({ ...item, status_message: 'Informational message' }).status,
  'unknown',
  'message alone is not failure',
)
assert.equal(
  credentialHealth({ ...item, status: 'invalid' }).status,
  'exception',
)
assert.equal(
  credentialHealth({ ...item, stats: { ...item.stats, recent: [true, false] } })
    .status,
  'available',
)
assert.equal(
  credentialHealth({ ...item, stats: { ...item.stats, recent: [false, true] } })
    .status,
  'unknown',
  'old success does not override latest failure',
)
const quota = {
  available: true,
  observed_at: new Date(now).toISOString(),
  credits_balance: 1.2345,
  reset_credits: {
    observed: true,
    can_reset: true,
    available_count: 2,
    expiries: [
      { id: 'credit-a', expires_at: new Date(now + 86400000).toISOString() },
    ],
  },
  windows: [
    {
      name: 'five_hour',
      remaining_percent: 75,
      reset_at: String(Math.floor((now + 100000) / 1000)),
      provider_window_id: 'rate-limit-5h',
      period_seconds: 18000,
      window_mode: 'fixed',
      cycle_start_ms: now - 18000000,
      cycle_end_ms: now + 100000,
      observed_at_ms: now,
      used_percent: 25,
      // Capacity T from the backend estimator: 1.234 at 25%.
      forecast_capacity_usd: 4.936,
      model_scope: { kind: 'all', complete: true },
      current_usage: {
        from_ms: now - 18000000,
        to_ms: now,
        matched: true,
        total_requests: 10,
        success_calls: 8,
        failure_calls: 2,
        total_tokens: 900,
        total_cost: 1.234,
        success_rate: 0.8,
        last_seen_ms: now - 1000,
        sync_status: 'ok',
        scope_match_status: 'complete',
      },
    },
  ],
}
assert.equal(credentialHealth(item, quota).status, 'available')
assert.equal(
  credentialHealth(item, {
    ...quota,
    windows: [...quota.windows, { name: 'weekly', remaining_percent: 0 }],
  }).status,
  'limited',
  'all rate windows must have quota',
)
assert.equal(
  credentialHealth({ ...item, disabled: true, status: 'active' }, quota).status,
  'disabled',
)
const options = {
  t: (_zh, en) => en,
  identity: (value) => `masked:${value}`,
  incomplete: true,
}
const view = buildAccountDetailViewModel(item, quota, options)
assert.equal(view.history.totalRequests, 10)
assert.equal(
  view.history.incomplete,
  true,
  'unattributed older data is never distributed',
)
assert.equal(view.history.firstSeenMs, Date.parse(item.stats.first))
assert.equal(
  view.overview.credential.fields.find((field) => field.key === 'account')
    .value,
  'masked:a@example.com',
)
assert.equal(
  view.overview.activity.metrics.find((field) => field.key === 'inputTokens')
    .value,
  500,
)
assert.equal(
  view.quota.resetCreditsAvailableCount,
  2,
  'reset counts are separate from credits balance',
)
assert.equal(
  view.overview.capacity.fields.find((field) => field.key === 'credits').value,
  1.2345,
)
assert.equal(view.quota.resetCreditExpiries.length, 1)
assert.equal(view.quota.windows[0].forecast.requests, 40)
assert.equal(
  view.quota.windows[0].forecast.cost,
  4.94,
  'retain Plus prediction cent-rounding internally',
)
assert.equal(view.quota.windows[0].currentUsage.successRate, 80)
assert.equal(view.quota.windows[0].group, 'standard')
const modelView = buildAccountDetailViewModel(
  item,
  {
    ...quota,
    windows: [
      {
        ...quota.windows[0],
        model_scope: { kind: 'family', key: 'spark', complete: false },
      },
    ],
  },
  options,
)
assert.equal(modelView.quota.windows[0].group, 'model')
assert.equal(
  modelView.quota.windows[0].forecast,
  null,
  'unknown model attribution cannot yield a prediction',
)
assert.equal(timestamp('invalid'), null)
assert.equal(timestamp('0'), null)
assert.equal(timestamp(1730000000), 1730000000000)
console.log('credential detail / health / lifetime presentation tests passed')

assert.equal(
  credentialHealth(
    {
      ...item,
      status: 'active',
      stats: {
        ...item.stats,
        recent: [true],
        latest: new Date(now + 1000).toISOString(),
      },
    },
    quota,
  ).basis,
  'request',
)
assert.equal(
  credentialHealth(
    {
      ...item,
      status: 'active',
      stats: { ...item.stats, recent: [true], latest: quota.observed_at },
    },
    quota,
  ).basis,
  'request',
)
assert.equal(
  credentialHealth(
    { ...item, status: 'active', stats: { ...item.stats, recent: [true] } },
    quota,
  ).basis,
  'quota',
)
assert.deepEqual(getQuotaResetRemainingDuration(now + 86400000, now), {
  unit: 'day',
  value: 1,
})
assert.deepEqual(getQuotaResetRemainingDuration(now + 86399000, now), {
  unit: 'hour',
  value: 23,
})
assert.deepEqual(getQuotaResetRemainingDuration(now + 60000, now), {
  unit: 'minute',
  value: 1,
})
assert.deepEqual(getQuotaResetRemainingDuration(now + 59000, now), {
  unit: 'subminute',
  value: 0,
})
assert.equal(getQuotaResetRemainingDuration(now, now), null)
assert.equal(getQuotaResetRemainingDuration(NaN, now), null)

// Account-level Codex quota is standard; Spark and explicit model scopes are not.
for (const kind of [
  'all',
  'codex_main',
  'codex_spark',
  'models',
  'family',
]) {
  const scoped = buildAccountDetailViewModel(
    item,
    {
      ...quota,
      windows: [{ ...quota.windows[0], model_scope: { kind, complete: true } }],
    },
    options,
  )
  assert.equal(
    scoped.quota.windows[0].group,
    ['all', 'codex_main'].includes(kind)
      ? 'standard'
      : 'model',
    `scope ${kind}`,
  )
}
const unknownScope = buildAccountDetailViewModel(
  item,
  {
    ...quota,
    windows: [
      {
        ...quota.windows[0],
        model_scope: { kind: 'feature', key: 'unknown', complete: false },
      },
    ],
  },
  options,
)
assert.equal(unknownScope.quota.windows[0].modelScope.complete, false)
assert.equal(
  unknownScope.quota.windows[0].forecast,
  null,
  'unknown scope must not be fabricated as complete',
)
const monetary = buildAccountDetailViewModel(
  item,
  {
    ...quota,
    windows: [
      {
        ...quota.windows[0],
        kind: 'billing',
        window_mode: 'non_window',
        model_scope: { kind: 'models', complete: true },
      },
    ],
  },
  options,
)
assert.equal(
  monetary.quota.windows[0].group,
  'other',
  'monetary quota is not a model window',
)

// Ensure zh and en detail dictionaries stay in sync and cover reset expiry keys.
import { readFileSync } from 'node:fs'
const zhMessages = JSON.parse(
  readFileSync(new URL('./detailMessages.zh.json', import.meta.url), 'utf8'),
)
const enMessages = JSON.parse(
  readFileSync(new URL('./detailMessages.en.json', import.meta.url), 'utf8'),
)
assert.deepEqual(
  Object.keys(zhMessages).sort(),
  Object.keys(enMessages).sort(),
  'zh and en detail message dictionaries must have identical key sets',
)
for (const key of [
  'codex_quota.reset_credit_expiry_remaining_days',
  'codex_quota.reset_credit_expiry_remaining_hours',
  'codex_quota.reset_credit_expiry_remaining_minutes',
  'codex_quota.reset_credit_expiry_remaining_less_than_minute',
  'accounts.list_plan_remaining_days',
  'auth_files.codex_plan_filter_unknown',
]) {
  assert.ok(zhMessages[key], `missing zh detail key: ${key}`)
  assert.ok(enMessages[key], `missing en detail key: ${key}`)
}
