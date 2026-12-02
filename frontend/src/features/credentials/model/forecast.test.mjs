import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
const require = createRequire(import.meta.url)
const { build } = require('esbuild')
const dir = new URL('./', import.meta.url)
const entry = `export { estimateWindowUsage } from ${JSON.stringify(fileURLToPath(new URL('estimateWindowUsage.ts', dir)))};export {maskQuotaAccountText} from ${JSON.stringify(fileURLToPath(new URL('maskQuotaAccountText.ts', dir)))};export {windowUsagePresentation} from ${JSON.stringify(fileURLToPath(new URL('windowUsageAdapter.ts', dir)))};`
const result = await build({
  stdin: { contents: entry, resolveDir: fileURLToPath(dir) },
  bundle: true,
  write: false,
  format: 'esm',
  platform: 'node',
})
const { estimateWindowUsage, maskQuotaAccountText, windowUsagePresentation } =
  await import(
    `data:text/javascript;base64,${Buffer.from(result.outputFiles[0].text).toString('base64')}`
  )
assert.equal(maskQuotaAccountText('zyh123@126.com'), 'zyh***@126.com')
assert.equal(
  maskQuotaAccountText('codex-user@example.com-team.json'),
  'cod***@example.com-team.json',
)
assert.equal(
  maskQuotaAccountText('personal-codex-account.json'),
  'per***ount.json',
)
// The cycle total is the backend's capacity T (cost 1.234 at 25% -> 4.936);
// requests and tokens scale by the same factor.
assert.deepEqual(
  estimateWindowUsage({
    usedPercent: 25,
    capacityCost: 4.936,
    current: { requests: 10, tokens: 100, cost: 1.234 },
    previous: null,
  }),
  { requests: 40, tokens: 400, cost: 4.94, basis: 'quota' },
)
// The card never extrapolates on its own: without T it uses the previous cycle.
assert.deepEqual(
  estimateWindowUsage({
    usedPercent: 25,
    capacityCost: null,
    current: { requests: 10, tokens: 100, cost: 1.234 },
    previous: { requests: 30, tokens: 300, cost: 3 },
  }),
  { requests: 30, tokens: 300, cost: 3, basis: 'previous' },
)
// An exhausted window kept usable by extra credits: the forecast is the frozen
// capacity, however much usage piles up past it.
for (const cost of [20, 35, 80]) {
  assert.deepEqual(
    estimateWindowUsage({
      usedPercent: 100,
      capacityCost: 20,
      current: { requests: cost * 10, tokens: cost * 1000, cost },
      previous: null,
    }),
    {
      requests: 200,
      tokens: 20000,
      cost: 20,
      basis: 'quota',
    },
  )
}
// Exhausted without a known capacity: never extrapolate from current usage.
assert.equal(
  estimateWindowUsage({
    usedPercent: 100,
    current: { requests: 50, tokens: 500, cost: 30 },
    previous: null,
  }),
  null,
)
assert.deepEqual(
  estimateWindowUsage({
    usedPercent: 100,
    capacityCost: null,
    current: { requests: 50, tokens: 500, cost: 30 },
    previous: { requests: 40, tokens: 400, cost: 18 },
  }),
  { requests: 40, tokens: 400, cost: 18, basis: 'previous' },
)
assert.deepEqual(
  estimateWindowUsage({
    usedPercent: 0,
    current: { requests: 0, tokens: 0, cost: 0 },
    previous: { requests: 3, tokens: 9, cost: 0.1 },
  }),
  { requests: 3, tokens: 9, cost: 0.1, basis: 'previous' },
)
assert.equal(
  estimateWindowUsage({
    usedPercent: NaN,
    current: { requests: 1, tokens: 1, cost: 1 },
  }),
  null,
)
const now = Date.now()
const usage = {
  from_ms: now - 10000,
  to_ms: now,
  matched: true,
  total_requests: 10,
  success_calls: 10,
  failure_calls: 0,
  total_tokens: 100,
  total_cost: 1,
  success_rate: 1,
  last_seen_ms: now - 100,
  sync_status: 'ready',
  scope_match_status: 'complete',
}
const window = {
  name: '5h',
  provider_window_id: 'main',
  remaining_percent: 75,
  used_percent: 25,
  reset_at: '',
  window_mode: 'fixed',
  cycle_start_ms: now - 10000,
  cycle_end_ms: now + 10000,
  observed_at_ms: now,
  // Capacity T from the backend estimator: cost 1 at 25%.
  forecast_capacity_usd: 4,
  model_scope: { kind: 'all', complete: true },
  current_usage: usage,
  previous_usage: { ...usage, total_tokens: 200, total_cost: 2 },
}
const item = { id: 'identity' }
assert.equal(windowUsagePresentation(item, window).forecastTokens, 400)
assert.equal(
  windowUsagePresentation(item, { ...window, window_mode: 'rolling' }).forecast,
  null,
)
assert.equal(
  windowUsagePresentation(item, { ...window, cycle_end_ms: now - 1 }).forecast,
  null,
)
assert.equal(
  windowUsagePresentation(item, {
    ...window,
    model_scope: { kind: 'feature', complete: false },
  }).forecast,
  null,
)
assert.equal(
  windowUsagePresentation(item, {
    ...window,
    current_usage: { ...usage, matched: false },
  }).hasTrustedCurrentActual,
  false,
)
assert.equal(
  windowUsagePresentation(item, {
    ...window,
    current_usage: { ...usage, last_seen_ms: now + 1 },
  }).forecast,
  null,
)
assert.equal(
  windowUsagePresentation(item, {
    ...window,
    used_percent: 0,
    // The backend has no capacity at 0% used.
    forecast_capacity_usd: undefined,
    current_usage: { ...usage, total_tokens: 300, total_cost: 3 },
  }).forecast,
  null,
)
console.log('Credential forecast and masking checks passed')
