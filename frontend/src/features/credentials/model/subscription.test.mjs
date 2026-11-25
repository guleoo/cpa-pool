// Runs the actual Plus plan/subscription port and Helper Codex capability guards.
import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
const require = createRequire(import.meta.url)
const { build } = require('esbuild')
const dir = new URL('./', import.meta.url)
const result = await build({
  stdin: {
    contents: `export * from ${JSON.stringify(fileURLToPath(new URL('accountSubscriptionPresentation.ts', dir)))};export * from ${JSON.stringify(fileURLToPath(new URL('plans/presentation.ts', dir)))};export {buildAccountDetailViewModel} from ${JSON.stringify(fileURLToPath(new URL('accountDetailViewModel.ts', dir)))};`,
    resolveDir: fileURLToPath(dir),
  },
  bundle: true,
  write: false,
  format: 'esm',
  platform: 'node',
})
const {
  buildAccountSubscriptionPresentation,
  resolveCodexSubscriptionUntilMs,
  parseValidSubscriptionUntilMs,
  getPlanPresentation,
  isCodexCredential,
  codexCreditsBalance,
  codexResetCount,
  buildAccountDetailViewModel,
} = await import(
  `data:text/javascript;base64,${Buffer.from(result.outputFiles[0].text).toString('base64')}`
)
const now = Date.parse('2026-11-18T00:00:00+08:00')
const day = 86400000
const tokenExpiry = new Date(now + 10 * day).toISOString()
const row = {
  provider: 'codex',
  plan: 'pro',
  subscription_active_until: tokenExpiry,
}
function presentation(patch = {}, quota = undefined) {
  return buildAccountSubscriptionPresentation({
    row: { ...row, ...patch },
    codexQuota: quota,
    nowMs: now,
  })
}
for (const [raw, canonical, label] of [
  ['pro', 'pro_20x', 'Pro 20x'],
  ['pro_20x', 'pro_20x', 'Pro 20x'],
  ['prolite', 'pro_5x', 'Pro 5x'],
  ['pro-lite', 'pro_5x', 'Pro 5x'],
  ['plus', 'plus', 'Plus'],
  ['team', 'team', 'Team'],
  ['free', 'free', 'Free'],
]) {
  const result = getPlanPresentation({ provider: 'codex', planType: raw })
  assert.equal(result.canonicalPlanType, canonical)
  assert.equal(result.shortLabel, label)
}
assert.equal(
  getPlanPresentation({ provider: 'claude', planType: 'plan_max20' })
    .shortLabel,
  'Max 20x',
)
assert.equal(
  getPlanPresentation({ provider: 'antigravity', planType: 'ultra_lite' })
    .shortLabel,
  'Ultra Lite',
)
assert.equal(
  getPlanPresentation({ provider: 'codex', planType: ' Custom Tier ' })
    .shortLabel,
  'Custom Tier',
  'unknown plan retains actual label',
)
assert.equal(presentation().remainingDays, 10)
assert.equal(presentation().subscriptionUntilMs, Date.parse(tokenExpiry))
assert.equal(presentation().liveSubscriptionUntilMs, null)
assert.equal(
  presentation().subscriptionUntilLabelKey,
  'accounts.detail_subscription_until_token',
)
const liveExpiry = new Date(now + 2 * day + 1).toISOString()
const live = presentation(
  {},
  { plan_type: 'prolite', subscription_active_until: liveExpiry },
)
assert.equal(live.effectivePlanType, 'prolite')
assert.equal(live.planPresentation.shortLabel, 'Pro 5x')
assert.equal(
  live.remainingDays,
  3,
  'a partial day rounds up exactly as Plus does',
)
assert.equal(
  live.subscriptionUntilMs,
  Date.parse(liveExpiry),
  'live expiry overrides token expiry',
)
assert.equal(
  live.subscriptionUntilLabelKey,
  'accounts.detail_subscription_until',
)
assert.equal(
  presentation({}, { plan_type: null, subscription_active_until: 'invalid' })
    .remainingDays,
  10,
  'invalid live expiry falls back to parsed token evidence',
)
assert.equal(
  presentation(
    {},
    {
      plan_type: 'pro',
      subscription_active_until: new Date(now - 1).toISOString(),
    },
  ).remainingDays,
  null,
  'expired live evidence must not fall back to a future token',
)
assert.equal(
  presentation({ subscription_active_until: new Date(now).toISOString() })
    .remainingDays,
  null,
)
assert.equal(
  presentation({ subscription_active_until: new Date(now + 1).toISOString() })
    .remainingDays,
  1,
)
for (const subscription_active_until of [
  null,
  '',
  'invalid',
  0,
  '0',
  NaN,
  Infinity,
  -10,
]) {
  assert.equal(presentation({ subscription_active_until }).remainingDays, null)
}
for (const plan of ['', 'unknown', 'Custom Tier', 'free']) {
  assert.equal(
    presentation({ plan }).remainingDays,
    null,
    `${plan || 'missing'} is not evidence of a paid subscription`,
  )
}
for (const provider of ['openai', 'claude', 'antigravity', 'xai']) {
  assert.equal(presentation({ provider }).remainingDays, null)
  assert.equal(
    resolveCodexSubscriptionUntilMs({ ...row, provider }).subscriptionUntilMs,
    null,
  )
  assert.equal(isCodexCredential(provider), false)
}
assert.equal(parseValidSubscriptionUntilMs(String(now / 1000)), now)
assert.equal(parseValidSubscriptionUntilMs(now), now)
assert.equal(
  parseValidSubscriptionUntilMs('2026-11-18T00:00:00.123456789+08:00'),
  now + 123,
)
const quota = {
  plan_type: 'pro',
  subscription_active_until: liveExpiry,
  observed_at: new Date(now).toISOString(),
  available: false,
  windows: [],
  credits_balance: 12.3456,
  reset_credits: {
    available_count: 3,
    observed: true,
    expiries: [{ id: 'reset', expires_at: liveExpiry }],
    can_reset: true,
  },
}
assert.equal(codexCreditsBalance('codex', quota), 12.3456)
assert.equal(codexResetCount('codex', quota), 3)
for (const credits_balance of [null, 0, -10, NaN, Infinity]) {
  assert.equal(
    codexCreditsBalance('codex', { ...quota, credits_balance }),
    null,
  )
}
const detailItem = {
  ...row,
  id: 'a',
  name: 'a.json',
  auth_index: 'a',
  account: 'a@example.com',
  status: 'active',
  status_message: '',
  note: '',
  priority: 0,
  created: '',
  file_count: 1,
  stats: {
    requests: 0,
    failed: 0,
    tokens: 0,
    cost: 0,
    unpriced: 0,
    latest: '',
    recent: [],
  },
}
for (const provider of ['openai', 'claude', 'antigravity', 'xai']) {
  assert.equal(
    codexCreditsBalance(provider, quota),
    null,
    `${provider} must not show Codex balance`,
  )
  assert.equal(
    codexResetCount(provider, quota),
    null,
    `${provider} must not show Codex reset credits`,
  )
  const view = buildAccountDetailViewModel({ ...detailItem, provider }, quota, {
    t: (_zh, en) => en,
    identity: (value) => value,
    incomplete: false,
  })
  assert.equal(view.quota.canReset, false)
  assert.equal(view.quota.resetCreditsAvailableCount, null)
  assert.deepEqual(view.quota.resetCreditExpiries, [])
  assert.equal(
    view.overview.capacity.fields.some((field) => field.key === 'credits'),
    false,
  )
}
console.log(
  'Subscription tiers / expiry / precedence / Codex-only UI tests passed',
)
