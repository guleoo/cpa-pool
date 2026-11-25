import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

const result = await build({
  entryPoints: [fileURLToPath(new URL('./requestRate.ts', import.meta.url))],
  bundle: true, write: false, format: 'esm', platform: 'node',
})
const { formatRequestRate } = await import(`data:text/javascript;base64,${Buffer.from(result.outputFiles[0].text).toString('base64')}`)
for (const [records, total, expected] of [
  [0, 0, '0.00%'], [0, 100, '0.00%'], [100, 100, '100.00%'],
  [199, 200, '99.50%'], [99999, 100000, '99.99%'],
  [9999999, 10000000, '99.99%'], [29, 100, '29.00%'],
  [1, 100000, '<0.01%'], [1, 10000, '0.01%'],
]) {
  assert.equal(formatRequestRate(records, total), expected, `${records}/${total}`)
}
console.log('PASS: request rates retain two decimals and never round partial success to 100%')
