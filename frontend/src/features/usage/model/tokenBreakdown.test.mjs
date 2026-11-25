import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'

const result = await build({
  entryPoints: [fileURLToPath(new URL('./tokenBreakdown.ts', import.meta.url))],
  bundle: true, write: false, format: 'esm', platform: 'node',
})
const { tokenBreakdown } = await import(`data:text/javascript;base64,${Buffer.from(result.outputFiles[0].text).toString('base64')}`)
const parts = tokenBreakdown({ input_tokens: 800, output_tokens: 200, cached_tokens: 600, reasoning_tokens: 100 })
assert.deepEqual(parts.map(({ key, value }) => [key, value]), [['input', 800], ['output', 200]])
assert.equal(parts.reduce((total, part) => total + part.value, 0), 1000, 'cache and reasoning must not inflate the total')
assert.equal(parts[0].included, 600)
assert.equal(parts[1].included, 100)
assert.equal(parts[0].value / 1000, .8, 'input includes cache and remains 80% of total')
assert.equal(parts[1].value / 1000, .2, 'output includes reasoning and remains 20% of total')
assert.deepEqual(tokenBreakdown(null).map(part => part.value), [0, 0])
assert.equal(tokenBreakdown({ input_tokens: 0, output_tokens: 0, cached_tokens: 0, reasoning_tokens: 0 }).reduce((n, part) => n + part.value, 0), 0)
console.log('PASS: token composition keeps cache in input and reasoning in output without double-counting')
