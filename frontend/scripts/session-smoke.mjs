import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'

const root = fileURLToPath(new URL('..', import.meta.url))
const server = await createServer({ root, logLevel: 'error', server: { middlewareMode: true } })
const originalNow = Date.now
let now = 100_000
const storage = new Map()
Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
  getItem: (key) => storage.get(key) ?? null,
  setItem: (key, value) => storage.set(key, String(value)),
} })
Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { language: 'en-US', languages: ['en-US'] } })
Object.defineProperty(globalThis, 'document', { configurable: true, value: { documentElement: { lang: '' } } })
Object.defineProperty(globalThis, 'window', { configurable: true, value: new EventTarget() })
Date.now = () => now

try {
  const session = await server.ssrLoadModule('/src/features/auth/state/currentUser.ts')
  const user = { id: 1, username: 'admin', is_admin: true, must_change_password: false }
  let checks = 0
  const load = async () => { checks += 1; return user }
  const first = session.ensureCurrentUser(load)
  assert.equal(session.ensureCurrentUser(load), first, 'concurrent navigation checks share one request')
  assert.deepEqual(await first, user)
  now += 29_000
  assert.deepEqual(await session.ensureCurrentUser(load), user)
  assert.equal(checks, 1, 'recently verified navigation does not wait on auth/me')
  now += 1_001
  const changedRole = { ...user, is_admin: false }
  assert.deepEqual(await session.ensureCurrentUser(async () => { checks += 1; return changedRole }), changedRole)
  assert.equal(checks, 2, 'expired cache refreshes permissions')

  session.setCurrentUser(null)
  let finish
  const late = session.ensureCurrentUser(() => new Promise((resolve) => { finish = resolve }))
  session.notifySessionChanged()
  finish(user)
  await assert.rejects(late, /Session changed/)
  assert.equal(session.useCurrentUser().currentUser.value, null, 'late responses cannot undo logout')
  assert.equal(storage.has('cpa-helper-next-session-event'), true)

  session.setCurrentUser(user)
  const event = new Event('storage')
  Object.defineProperty(event, 'key', { value: 'cpa-helper-next-session-event' })
  window.dispatchEvent(event)
  assert.equal(session.useCurrentUser().currentUser.value, null, 'another tab changing sessions invalidates the cache')

  const { apiClient } = await server.ssrLoadModule('/src/shared/api/apiClient.ts')
  session.setCurrentUser(user)
  globalThis.fetch = async () => ({ ok: false, status: 401, json: async () => ({ detail: { code: 'authentication_required' } }) })
  await assert.rejects(apiClient.get('/users'))
  assert.equal(session.useCurrentUser().currentUser.value, null, 'HTTP 401 clears the navigation identity immediately')
  console.log('PASS: session singleflight, TTL/role refresh, logout race, cross-tab invalidation, HTTP 401')
} finally {
  Date.now = originalNow
  await server.close()
  for (const key of ['localStorage', 'navigator', 'document', 'window', 'fetch']) delete globalThis[key]
}
