import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'
const result = await build({ entryPoints: [fileURLToPath(new URL('./failurePopover.ts', import.meta.url))], bundle: true, write: false, format: 'esm', platform: 'node' })
const { failurePopoverPosition } = await import(`data:text/javascript;base64,${Buffer.from(result.outputFiles[0].text).toString('base64')}`)
const below = failurePopoverPosition({ left: 100, top: 100, bottom: 120 }, 1280, 720)
assert.equal(below.placement, 'below')
assert.equal(below.style.top, '128px')
assert.equal(below.style.maxHeight, '240px')
const edge = failurePopoverPosition({ left: 1260, top: 680, bottom: 700 }, 1280, 720)
assert.equal(edge.placement, 'above')
assert.equal(edge.style.left, '848px')
assert.equal(edge.style.bottom, '48px')
const mobile = failurePopoverPosition({ left: 310, top: 500, bottom: 520 }, 320, 640)
assert.equal(mobile.placement, 'above')
assert.equal(mobile.style.left, '12px')
assert.equal(mobile.style.maxWidth, '296px')
const short = failurePopoverPosition({ left: 40, top: 60, bottom: 80 }, 320, 160)
assert.equal(short.placement, 'below')
assert.equal(short.style.maxHeight, '60px')
console.log('PASS: failure panel flips at viewport edges and keeps copyable details within narrow screens')
