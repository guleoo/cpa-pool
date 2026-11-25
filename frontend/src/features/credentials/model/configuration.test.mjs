// Exercises the actual Vue editor with a mocked transport, including async races.
import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { setImmediate } from 'node:timers'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
const require = createRequire(import.meta.url)
const { build } = require('esbuild')
const dir = new URL('./', import.meta.url)
const entry = `export {useCredentialConfiguration} from ${JSON.stringify(fileURLToPath(new URL('useCredentialConfiguration.ts', dir)))};export {ref,nextTick,effectScope} from 'vue';`
const result = await build({
  stdin: { contents: entry, resolveDir: fileURLToPath(dir) },
  bundle: true,
  write: false,
  format: 'esm',
  platform: 'node',
  plugins: [
    {
      name: 'editor-transport',
      setup(build) {
        build.onResolve(
          { filter: /^(naive-ui|@\/shared\/i18n)$|credentialsApi$/ },
          (args) => ({ path: args.path, namespace: 'test-adapter' }),
        )
        build.onLoad({ filter: /.*/, namespace: 'test-adapter' }, (args) => ({
          contents:
            args.path === 'naive-ui'
              ? `export const useMessage=()=>({success(){},error(){}});`
              : args.path === '@/shared/i18n'
                ? `export const useI18n=()=>({t:(_zh,en)=>en,errorText:error=>error instanceof Error?error.message:String(error)});`
                : `export const actOnCredentials=(...args)=>globalThis.__credentialEditorRequest(...args);`,
          loader: 'js',
        }))
      },
    },
  ],
})
const { useCredentialConfiguration, ref, nextTick, effectScope } = await import(
  `data:text/javascript;base64,${Buffer.from(result.outputFiles[0].text).toString('base64')}`
)
const item = (id) => ({
  id,
  name: `${id}.json`,
  auth_index: id,
  provider: 'codex',
  account: `${id}@example.com`,
  file_count: 1,
  priority: 0,
  disabled: false,
  runtime_only: false,
})
const records = new Map([
  [
    'a',
    {
      'proxy-url': 'existing-proxy',
      headers: { Authorization: 'existing' },
      'excluded-models': ['gpt-old'],
    },
  ],
  ['b', { 'excluded-models': ['gpt-b'] }],
])
let saved = 0,
  failReload = false
const writes = []
globalThis.__credentialEditorRequest = async (targets, action, fields) => {
  const id = targets[0].id
  if (action === 'fields') {
    writes.push({ id, fields })
    records.set(id, { ...records.get(id), ...fields })
    return { items: [{ value: { status: 'ok' } }] }
  }
  if (failReload) throw Error('readback failed')
  return { items: [{ value: records.get(id) }] }
}
const scope = effectScope(),
  selected = ref(null),
  enabled = ref(false)
const editor = scope.run(() =>
  useCredentialConfiguration(selected, enabled, () => saved++),
)
async function flush() {
  await nextTick()
  await new Promise((resolve) => setImmediate(resolve))
  await nextTick()
}
selected.value = item('a')
enabled.value = true
await flush()
assert.equal(editor.loaded, true)
assert.equal(editor.form.proxy_url, 'existing-proxy')
editor.setExcluded('gpt-new')
editor.form.note = 'shared draft'
assert.equal(editor.dirty, true)
// Both tabs hold this same editor object; entering the other configuration tab
// keeps enabled=true and must retain model and form edits.
enabled.value = true
await flush()
assert.equal(editor.excluded, 'gpt-new')
assert.equal(editor.form.note, 'shared draft')
editor.reset()
assert.equal(editor.excluded, 'gpt-old')
assert.equal(editor.form.note, '')
assert.equal(editor.dirty, false)
editor.setExcluded('gpt-new')
await editor.save()
await flush()
assert.equal(saved, 1)
assert.deepEqual(writes[0], {
  id: 'a',
  fields: { 'excluded-models': ['gpt-new'] },
})
assert.equal(editor.form.proxy_url, 'existing-proxy')
assert.equal(editor.dirty, false)
let resolveOld
globalThis.__credentialEditorRequest = async (targets) =>
  targets[0].id === 'a'
    ? await new Promise((resolve) => {
        resolveOld = resolve
      })
    : { items: [{ value: records.get('b') }] }
void editor.load()
await flush()
selected.value = item('b')
await flush()
assert.equal(editor.excluded, 'gpt-b')
resolveOld({ items: [{ value: { 'excluded-models': ['stale-a'] } }] })
await flush()
assert.equal(
  editor.excluded,
  'gpt-b',
  'old load cannot overwrite new credential',
)
globalThis.__credentialEditorRequest = async (targets, action) => {
  if (action === 'fields') {
    failReload = true
    return { items: [{ value: { status: 'ok' } }] }
  }
  throw Error('readback failed')
}
editor.setExcluded('changed-b')
await editor.save()
await flush()
assert.equal(editor.loaded, false)
assert.equal(
  editor.canSave,
  false,
  'successful write with failed reconcile cannot reuse stale baseline',
)
assert.match(editor.error, /readback failed/)
failReload = false
globalThis.__credentialEditorRequest = async () => ({
  items: [{ value: { 'excluded-models': ['shared'] } }],
})
selected.value = { ...item('shared'), file_count: 2 }
await flush()
assert.equal(editor.sharedSourceReadOnly, true)
editor.setExcluded('should-not-edit')
assert.equal(editor.excluded, 'shared')
assert.equal(editor.canSave, false)
let resolveDisposed
globalThis.__credentialEditorRequest = () =>
  new Promise((resolve) => {
    resolveDisposed = resolve
  })
selected.value = item('pending')
await flush()
scope.stop()
resolveDisposed({
  items: [{ value: { 'excluded-models': ['after-disposal'] } }],
})
await flush()
assert.notEqual(
  editor.excluded,
  'after-disposal',
  'unmounted editor ignores in-flight requests',
)
delete globalThis.__credentialEditorRequest
console.log(
  'Shared configuration draft / changed-only save / stale response guards passed',
)
