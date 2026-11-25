// Executes the directly ported Plus rule algorithms and Helper draft safety boundaries.
import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
const require = createRequire(import.meta.url)
const { build } = require('esbuild')
const dir = new URL('./', import.meta.url)
const entry = ['accountModelRules.ts', 'configurationDraft.ts']
  .map(
    (file) =>
      `export * from ${JSON.stringify(fileURLToPath(new URL(file, dir)))};`,
  )
  .join('')
const output = await build({
  stdin: { contents: entry, resolveDir: fileURLToPath(dir) },
  bundle: true,
  write: false,
  format: 'esm',
  platform: 'node',
})
const {
  getAccountModelExclusionPriority,
  buildAccountModelRuleProjection,
  resolveAccountModelRuleIdentity,
  matchesAccountModelRule,
  setEffectiveAccountModelExactRule,
  buildAccountModelRuleDiff,
  selectConfigurationRecord,
  configurationChanges,
} = await import(
  `data:text/javascript;base64,${Buffer.from(output.outputFiles[0].text).toString('base64')}`
)
for (const [version, want] of [
  ['v6.10.7', 'unknown'],
  ['v6.10.8', 'merge'],
  ['8.0.32', 'merge'],
  ['8.0.33', 'override'],
  ['v8.0.32-3-gabc1234', 'unknown'],
  ['custom', 'unknown'],
  [null, 'unknown'],
])
  assert.equal(getAccountModelExclusionPriority(version), want)
assert.equal(matchesAccountModelRule('GPT-5-Mini', 'gpt-5-*'), true)
assert.equal(matchesAccountModelRule('gpt-5-mini', 'gpt-5.*'), false)
assert.equal(matchesAccountModelRule('other-model', 'gpt-*'), false)
const args = {
  provider: 'codex',
  runtimeModels: [
    { id: 'gpt-main', display_name: 'Main', type: 'chat', owned_by: 'openai' },
    { id: 'gpt-second' },
  ],
  modelDefinitions: [
    { id: 'gpt-main' },
    { id: 'gpt-second' },
    { id: 'gpt-hidden' },
  ],
  credentialRules: ['gpt-second'],
  globalRules: { codex: ['gpt-main', 'gpt-hidden'] },
}
const merged = buildAccountModelRuleProjection({
  ...args,
  exclusionPriority: 'merge',
})
assert.deepEqual(
  merged.rows.map((row) => [row.id, row.scope]),
  [
    ['gpt-main', 'global'],
    ['gpt-second', 'credential'],
    ['gpt-hidden', 'global'],
  ],
)
assert.equal(merged.rows[0].display_name, 'Main')
assert.equal(merged.rows[0].type, 'chat')
assert.equal(merged.rows[0].owned_by, 'openai')
const overridden = buildAccountModelRuleProjection({
  ...args,
  exclusionPriority: 'override',
})
assert.deepEqual(
  overridden.rows.map((row) => [row.id, row.scope]),
  [
    ['gpt-main', 'available'],
    ['gpt-second', 'credential'],
  ],
)
const shared = buildAccountModelRuleProjection({
  ...args,
  credentialRulesShared: true,
  exclusionPriority: 'merge',
})
assert.equal(shared.rows[1].scope, 'shared')
const unknown = buildAccountModelRuleProjection({
  ...args,
  globalRulesKnown: false,
})
assert.equal(
  unknown.rows[0].scope,
  'unknown',
  'missing global rules cannot mean available',
)
const ambiguous = buildAccountModelRuleProjection({
  ...args,
  exclusionPriority: 'unknown',
})
assert.equal(
  ambiguous.rows[0].scope,
  'unknown',
  'unknown precedence is not guessed',
)
assert.deepEqual(
  resolveAccountModelRuleIdentity({
    modelId: 'prefix/gpt-main',
    credentialPrefix: 'prefix',
    modelDefinitions: [{ id: 'gpt-main' }],
  }),
  { ruleModelId: 'gpt-main', ruleModelIdResolved: true },
)
assert.equal(
  resolveAccountModelRuleIdentity({
    modelId: 'prefix/gpt-main',
    credentialPrefix: 'prefix',
    modelDefinitions: [],
  }).ruleModelIdResolved,
  false,
)
const next = setEffectiveAccountModelExactRule({
  credentialRules: [],
  globalRules: ['gpt-hidden'],
  exclusionPriority: 'override',
  modelId: 'gpt-main',
  excluded: true,
})
assert.deepEqual(
  next,
  ['gpt-hidden', 'gpt-main'],
  'first credential override preserves inherited global exclusions',
)
assert.equal(
  setEffectiveAccountModelExactRule({
    credentialRules: ['gpt-main'],
    globalRules: ['gpt-main'],
    exclusionPriority: 'override',
    modelId: 'gpt-main',
    excluded: false,
  }),
  null,
  'empty list would re-inherit a global exclusion',
)
assert.deepEqual(
  setEffectiveAccountModelExactRule({
    credentialRules: ['gpt-*', 'prefix/gpt-main'],
    globalRules: [],
    exclusionPriority: 'merge',
    modelId: 'gpt-main',
    excluded: false,
    equivalentExactModelIds: ['prefix/gpt-main'],
  }),
  ['gpt-*'],
  'removing exact rule retains wildcard',
)
assert.deepEqual(
  buildAccountModelRuleDiff('gpt-main\ngpt-second', 'gpt-second\ngpt-third'),
  { added: ['gpt-third'], removed: ['gpt-main'], unchanged: ['gpt-second'] },
)
const current = {
  'excluded-models': ['gpt-main'],
  headers: { Authorization: 'existing' },
  websockets: false,
  proxy_url: 'existing',
}
assert.deepEqual(
  configurationChanges(
    { ...current, 'excluded-models': ['gpt-second'] },
    current,
    ['proxy-url'],
  ),
  { 'excluded-models': ['gpt-second'] },
  'model save changes no unrelated optional values or proxy aliases',
)
assert.deepEqual(
  configurationChanges({ ...current, proxy_url: 'new' }, current, [
    'proxy-url',
  ]),
  { proxy_url: 'new', 'proxy-url': null },
)
assert.equal(
  selectConfigurationRecord([{ auth_index: 'a' }, { auth_index: 'a' }], {
    auth_index: 'a',
    file_count: 2,
  }),
  null,
  'ambiguous virtual identity rejected',
)
assert.equal(
  selectConfigurationRecord([{ auth_index: 'a' }], {
    auth_index: '',
    file_count: 1,
  }),
  null,
  'empty auth index cannot select a record',
)
assert.equal(
  selectConfigurationRecord(
    { prefix: 'shared' },
    { auth_index: 'a', file_count: 2 },
  ).sharedReadOnly,
  true,
)
assert.equal(
  selectConfigurationRecord([{ auth_index: 'a' }, { auth_index: 'b' }], {
    auth_index: 'b',
    file_count: 2,
  }).record.auth_index,
  'b',
)
console.log(
  'Plus model precedence / effective rules / shared draft field safety passed',
)
