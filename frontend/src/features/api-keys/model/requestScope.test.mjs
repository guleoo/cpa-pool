import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
const require = createRequire(import.meta.url)
const { build } = require('esbuild')
const built = await build({
  entryPoints: [fileURLToPath(new URL('requestScope.ts', import.meta.url))],
  bundle: true,
  write: false,
  format: 'esm',
  platform: 'node',
})
const { createRequestScope } = await import(
  `data:text/javascript;base64,${Buffer.from(built.outputFiles[0].text).toString('base64')}`
)
const scope = createRequestScope()
for (const changedContext of ['key', 'model', 'endpoint', 'closed modal']) {
  const previous = scope.begin()
  scope.invalidate()
  assert.equal(scope.isCurrent(previous), false, `${changedContext} discards stale replies and errors`)
  const current = scope.begin()
  assert.equal(scope.isCurrent(current), true, 'a new test can run before the previous test finishes')
  assert.equal(scope.isCurrent(previous), false, 'late completion cannot clear the new test loading state')
}
const models = createRequestScope()
const beforeMutation = models.begin()
models.invalidate()
assert.equal(models.isCurrent(beforeMutation), false, 'key mutations discard an in-flight old model list')
const firstRefresh = models.begin()
const lastRefresh = models.begin()
assert.equal(models.isCurrent(firstRefresh), false, 'an older model refresh cannot replace the latest list')
assert.equal(models.isCurrent(lastRefresh), true)
assert.equal(scope.isCurrent(lastRefresh), false, 'model list and generation have independent scopes')
