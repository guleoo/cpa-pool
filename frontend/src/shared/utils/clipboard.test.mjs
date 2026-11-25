import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
const { build } = createRequire(import.meta.url)('esbuild')
const built = await build({
  entryPoints: [fileURLToPath(new URL('clipboard.ts', import.meta.url))],
  bundle: true, write: false, format: 'esm', platform: 'node',
  plugins: [{ name: 'test-localization', setup(builder) {
    builder.onResolve({ filter: /^@\/shared\/i18n$/ }, () => ({ path: 'localization', namespace: 'test' }))
    builder.onLoad({ filter: /.*/, namespace: 'test' }, () => ({ contents: 'export const localize = (zh) => zh' }))
  } }],
})
const { copyToClipboard } = await import(`data:text/javascript;base64,${Buffer.from(built.outputFiles[0].text).toString('base64')}`)
function environment({ modal = false, native, copyAccepted = true, focusAccepted = true } = {}) {
  const state = { text: 'original clipboard', created: 0, copied: 0, restored: false, nodes: [] }
  let doc
  class Element {
    constructor(kind) { this.kind = kind; this.style = {}; this.value = ''; this.selected = false }
    appendChild(child) { child.parent = this; state.nodes.push(child) }
    closest() { return modal ? dialog : null }
    setAttribute() {}
    focus() {
      if (this.kind === 'textarea' && (!focusAccepted || (modal && this.parent !== dialog))) doc.activeElement = button
      else doc.activeElement = this
    }
    select() { this.selected = true }
    setSelectionRange() { this.selected = true }
    remove() { state.nodes = state.nodes.filter(node => node !== this) }
  }
  const body = new Element('body'), dialog = new Element('dialog'), button = new Element('button')
  const range = {}
  const selection = { rangeCount: 1, getRangeAt: () => range, removeAllRanges() {}, addRange(value) { assert.equal(value, range); state.restored = true } }
  doc = {
    body, activeElement: button, getSelection: () => selection,
    createElement(kind) { state.created++; return new Element(kind) },
    execCommand(command) {
      assert.equal(command, 'copy'); state.copied++
      // Like the reproduced browser case, execCommand can return true even
      // when the trap stole focus and the clipboard retained the old value.
      if (copyAccepted && doc.activeElement.kind === 'textarea' && doc.activeElement.selected) state.text = doc.activeElement.value
      return copyAccepted
    },
  }
  Object.defineProperty(globalThis, 'HTMLElement', { configurable: true, value: Element })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: doc })
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard: native } })
  return { state, doc, button }
}
const values = [
  'http://cpa.example/v1',
  'http://cpa.example/v1/chat/completions',
  'Authorization: Bearer sk-test\nContent-Type: application/json',
  'curl -X POST \'http://cpa.example/v1/responses\' \\\n  -d \'{"input":"中文测试"}\'',
]
for (const value of values) {
  const { state, doc, button } = environment({ modal: true })
  await copyToClipboard(value)
  assert.equal(state.text, value, 'modal fallback must replace the actual clipboard text')
  assert.equal(state.copied, 1)
  assert.equal(state.nodes.length, 0, 'temporary input must be removed')
  assert.equal(doc.activeElement, button, 'button focus must be restored')
  assert.equal(state.restored, true, 'previous selection must be restored')
}
{
  const { state } = environment({ modal: true, native: { async writeText() { throw Error('NotAllowedError') } } })
  await copyToClipboard(values[2]); assert.equal(state.text, values[2], 'denied native API falls back inside the modal')
}
{
  const { state } = environment()
  await copyToClipboard(values[0]); assert.equal(state.text, values[0], 'ordinary page copy still works')
}
{
  let written
  const { state } = environment({ native: { async writeText(value) { written = value } } })
  await copyToClipboard(values[3]); assert.equal(written, values[3]); assert.equal(state.created, 0)
}
for (const options of [{ copyAccepted: false }, { focusAccepted: false }]) {
  const { state, doc, button } = environment({ modal: true, ...options })
  await assert.rejects(copyToClipboard(values[0]), /复制失败/)
  assert.equal(state.text, 'original clipboard'); assert.equal(state.nodes.length, 0); assert.equal(doc.activeElement, button)
  if (options.focusAccepted === false) assert.equal(state.copied, 0, 'do not report copy success after losing focus')
}
{
  const { state } = environment()
  await assert.rejects(copyToClipboard(''), /没有可复制的内容/); assert.equal(state.created, 0)
}
console.log('PASS: modal clipboard contents, native/denied APIs, page fallback, focus failure and cleanup')
