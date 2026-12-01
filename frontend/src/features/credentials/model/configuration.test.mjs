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
              ? `export const useMessage=()=>({success(message){globalThis.__credentialEditorSuccess.push(message)},error(){}});`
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
      excluded_models: ['gpt-old'],
    },
  ],
  ['b', { excluded_models: ['gpt-b'] }],
])
globalThis.__credentialEditorSuccess = []
let saved = 0,
  failReload = false,
  failWrite = false,
  ignoredFields = []
const writes = []
const transport = async (targets, action, fields) => {
  const id = targets[0].id
  if (action === 'fields') {
    writes.push({ id, fields })
    if (failWrite) throw Error('write failed')
    const next = structuredClone(records.get(id))
    for (const [key, value] of Object.entries(fields)) {
      if (ignoredFields.includes(key)) continue
      if (key === 'headers') {
        next.headers ??= {}
        for (const [name, val] of Object.entries(value)) {
          if (val.trim()) next.headers[name] = val.trim()
          else delete next.headers[name]
        }
        if (!Object.keys(next.headers).length) delete next.headers
      } else if (value === null) delete next[key]
      else next[key] = value
    }
    records.set(id, next)
    return { items: [{ value: { status: 'ok' } }] }
  }
  if (failReload) throw Error('readback failed')
  return { items: [{ value: records.get(id) }] }
}
globalThis.__credentialEditorRequest = transport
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
  fields: { excluded_models: ['gpt-new'] },
})
assert.equal(editor.form.proxy_url, 'existing-proxy')
assert.equal(editor.dirty, false)
// Canonical fields win over old aliases and never send alias:null alongside them.
assert.deepEqual(records.get('a').excluded_models, ['gpt-new'])
editor.form.proxy_url = 'new-proxy'
await editor.save()
assert.deepEqual(writes.at(-1).fields, { proxy_url: 'new-proxy' })
assert.equal(editor.form.proxy_url, 'new-proxy')
assert.equal(editor.dirty, false)

// Header deletion and renaming use CPA's merge semantics, including clearing all.
editor.headers = [{ key: 'X-New', value: ' new ' }]
await editor.save()
assert.deepEqual(writes.at(-1).fields, {
  headers: { Authorization: '', 'X-New': 'new' },
})
assert.deepEqual(records.get('a').headers, { 'X-New': 'new' })
assert.equal(editor.dirty, false)
editor.headers = []
await editor.save()
assert.deepEqual(writes.at(-1).fields, { headers: { 'X-New': '' } })
assert.equal(records.get('a').headers, undefined)
assert.equal(editor.dirty, false)

// All fields using the same save button are persisted, then cleared/reset.
assert.equal(editor.supportsWebsockets, true)
assert.equal(editor.supportsUsingApi, false)
Object.assign(editor.form, {
  priority: 7,
  note: 'My credential',
  prefix: 'account',
  proxy_url: 'http://proxy.example.com',
  websockets: true,
  weight: 3,
  disable_cooling: true,
  request_retry: 2,
})
editor.setExcluded('gpt-other')
await editor.save()
assert.equal(editor.dirty, false)
assert.equal(records.get('a').request_retry, 2)
assert.equal('using_api' in writes.at(-1).fields, false, 'codex never writes using_api')
assert.equal('base_url' in writes.at(-1).fields, false, 'credentials never write base_url')
Object.assign(editor.form, {
  priority: 0,
  note: '',
  prefix: '',
  proxy_url: '',
  websockets: false,
  weight: null,
  disable_cooling: false,
  request_retry: null,
})
editor.setExcluded('')
await editor.save()
assert.equal(editor.dirty, false)
assert.equal(records.get('a').priority, 0)
assert.equal(records.get('a').websockets, false)
assert.equal(records.get('a').weight, undefined)
assert.equal(records.get('a').request_retry, undefined)
assert.deepEqual(records.get('a').excluded_models, [])
editor.form.weight = 0
editor.form.request_retry = 0
await editor.save()
assert.equal(records.get('a').weight, 0)
assert.equal(records.get('a').request_retry, 0)

// Silent/partial writes may not report success or overwrite the user's draft.
let successes = globalThis.__credentialEditorSuccess.length
ignoredFields = ['excluded_models']
editor.setExcluded('must-persist')
editor.form.note = 'partly written'
await editor.save()
assert.equal(globalThis.__credentialEditorSuccess.length, successes)
assert.equal(editor.excluded, 'must-persist')
assert.equal(editor.form.note, 'partly written')
assert.equal(editor.dirty, true)
assert.equal(editor.canSave, true)
assert.match(editor.error, /excluded_models/)
ignoredFields = []
await editor.save()
assert.equal(editor.error, '')
assert.equal(editor.dirty, false)
assert.equal(globalThis.__credentialEditorSuccess.length, successes + 1)

// Explicit write failures and readback failures both keep draft/leave protection.
failWrite = true
editor.setExcluded('retry-model')
successes = globalThis.__credentialEditorSuccess.length
await editor.save()
assert.equal(editor.loaded, true)
assert.equal(editor.dirty, true)
assert.equal(editor.canSave, true)
assert.equal(editor.excluded, 'retry-model')
assert.match(editor.error, /write failed/)
assert.equal(globalThis.__credentialEditorSuccess.length, successes)
failWrite = false
failReload = true
await editor.save()
assert.equal(editor.loaded, true)
assert.equal(editor.dirty, true)
assert.equal(editor.canSave, true)
assert.equal(editor.excluded, 'retry-model')
assert.match(editor.error, /readback failed/)
assert.equal(globalThis.__credentialEditorSuccess.length, successes)
failReload = false
await editor.save()
assert.equal(editor.dirty, false)
assert.equal(globalThis.__credentialEditorSuccess.length, successes + 1)

// Object key order must not make an otherwise successful header save fail.
editor.headers = [
  { key: 'Z-Last', value: 'z' },
  { key: 'A-First', value: 'a' },
]
await editor.save()
assert.equal(editor.error, '')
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
resolveOld({ items: [{ value: { excluded_models: ['stale-a'] } }] })
await flush()
assert.equal(
  editor.excluded,
  'gpt-b',
  'old load cannot overwrite new credential',
)
globalThis.__credentialEditorRequest = async () => ({
  items: [{ value: { excluded_models: ['shared'] } }],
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
  items: [{ value: { excluded_models: ['after-disposal'] } }],
})
await flush()
assert.notEqual(
  editor.excluded,
  'after-disposal',
  'unmounted editor ignores in-flight requests',
)
delete globalThis.__credentialEditorRequest
delete globalThis.__credentialEditorSuccess
console.log(
  'Shared configuration draft / changed-only save / stale response guards passed',
)
