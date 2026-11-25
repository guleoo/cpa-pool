<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { Copy } from 'lucide-vue-next'
import { useMessage } from 'naive-ui'
import { useI18n } from '@/shared/i18n'
import { copyToClipboard } from '@/shared/utils/clipboard'
import { failurePopoverPosition } from '@/features/usage/model/failurePopover'

const props = defineProps<{ statusCode: number | null; summary: string | null }>()
const { t } = useI18n()
const message = useMessage()
const tooltipId = `${useId()}-failure-tooltip`
const triggerRef = ref<HTMLSpanElement | null>(null)
const tooltipRef = ref<HTMLDivElement | null>(null)
const open = ref(false)
const position = ref<ReturnType<typeof failurePopoverPosition> | null>(null)
const statusText = computed(() => props.statusCode ? `HTTP ${props.statusCode}` : t('失败', 'Failed'))
const summaryText = computed(() => props.summary?.trim() || t('未提供失败原因', 'No failure reason was provided'))
const copyText = computed(() => `${statusText.value}\n${summaryText.value}`)
const label = computed(() => `${statusText.value} · ${summaryText.value.slice(0, 96)}`)
let closeTimer: number | undefined
let frame: number | undefined

function clearCloseTimer() {
  if (closeTimer !== undefined) window.clearTimeout(closeTimer)
  closeTimer = undefined
}
function updatePosition() {
  if (!triggerRef.value) return
  position.value = failurePopoverPosition(triggerRef.value.getBoundingClientRect(), window.innerWidth, window.innerHeight)
}
function schedulePositionUpdate() {
  if (frame !== undefined) window.cancelAnimationFrame(frame)
  frame = window.requestAnimationFrame(() => { frame = undefined; updatePosition() })
}
function show() {
  clearCloseTimer()
  updatePosition()
  open.value = true
}
function hide() {
  clearCloseTimer()
  open.value = false
}
function requestHide() {
  clearCloseTimer()
  closeTimer = window.setTimeout(hide, 120)
}
function isInside(target: EventTarget | null) {
  return target instanceof Node && (triggerRef.value?.contains(target) || tooltipRef.value?.contains(target))
}
function onBlur(event: FocusEvent) {
  if (!isInside(event.relatedTarget)) requestHide()
}
function onPointerDown(event: PointerEvent) {
  if (!isInside(event.target)) hide()
}
function removeListeners() {
  window.removeEventListener('resize', schedulePositionUpdate)
  window.removeEventListener('scroll', schedulePositionUpdate, true)
  document.removeEventListener('pointerdown', onPointerDown)
  if (frame !== undefined) window.cancelAnimationFrame(frame)
  frame = undefined
}
watch(open, async (value) => {
  removeListeners()
  if (!value) return
  await nextTick()
  if (!open.value) return
  schedulePositionUpdate()
  window.addEventListener('resize', schedulePositionUpdate)
  window.addEventListener('scroll', schedulePositionUpdate, true)
  document.addEventListener('pointerdown', onPointerDown)
})
onBeforeUnmount(() => { open.value = false; clearCloseTimer(); removeListeners() })
async function copyDetails() {
  try {
    await copyToClipboard(copyText.value)
    message.success(t('已复制', 'Copied'))
  } catch (error) {
    message.error(error instanceof Error ? error.message : t('复制失败，请手动复制', 'Copy failed; copy the text manually'))
  }
}
</script>

<template>
  <span
    ref="triggerRef" class="trigger" tabindex="0" role="button"
    :aria-describedby="open ? tooltipId : undefined" :aria-label="label" :aria-expanded="open"
    @mouseenter="show" @mouseleave="requestHide" @focus="show" @blur="onBlur"
    @click.stop="show" @keydown.esc.stop.prevent="hide" @keydown.enter.prevent="show" @keydown.space.prevent="show"
  >
    <slot />
  </span>
  <Teleport to="body">
    <div
      v-if="open" :id="tooltipId" ref="tooltipRef" role="tooltip"
      :class="['tooltip', position?.placement === 'above' ? 'tooltipAbove' : 'tooltipBelow', 'tooltipOpen']"
      :style="position?.style"
      @mouseenter="clearCloseTimer" @mouseleave="requestHide" @focusin="show" @focusout="onBlur"
      @keydown.esc.stop.prevent="hide"
    >
      <button type="button" class="copyButton" :title="t('复制', 'Copy')" :aria-label="t('复制失败原因', 'Copy failure reason')" @click.stop.prevent="copyDetails">
        <Copy :size="13" />
      </button>
      <span class="status">{{ statusText }}</span>
      <span class="body">{{ summaryText }}</span>
    </div>
  </Teleport>
</template>

<style scoped>
.trigger {
  position: relative;
  display: inline-flex;
  width: fit-content;
  max-width: 100%;
  align-items: center;
  border-radius: 4px;
  outline: none;
  cursor: pointer;
}

.trigger:focus-visible {
  text-decoration: underline;
  text-underline-offset: 3px;
}

.tooltip {
  --failure-surface: var(--cpa-surface);
  --failure-surface-elevated: color-mix(in srgb, var(--cpa-surface) 82%, var(--cpa-surface-muted));
  --failure-surface-hover: color-mix(in srgb, var(--cpa-primary-wash) 74%, var(--cpa-surface));
  --failure-ink: var(--cpa-text);
  --failure-muted: var(--cpa-text-muted);
  --failure-line: var(--cpa-border);
  --failure-accent: var(--cpa-primary);
  --failure-accent-strong: var(--cpa-primary-pressed);
  --failure-red: var(--cpa-danger);

  position: fixed;
  z-index: 2030;
  display: grid;
  gap: 8px;
  width: max-content;
  min-width: 220px;
  max-width: min(420px, calc(100vw - 48px));
  max-height: 240px;
  overflow: auto;
  padding: 10px 42px 10px 12px;
  border: 1px solid color-mix(in srgb, var(--failure-red) 26%, var(--failure-line));
  border-radius: 8px;
  background: var(--failure-surface-elevated);
  box-shadow: var(--cpa-shadow);
  color: var(--failure-ink);
  font-size: 12px;
  line-height: 1.45;
  opacity: 0;
  pointer-events: none;
  transform: translateY(-4px);
  transition:
    opacity 0.12s ease,
    transform 0.12s ease;
  visibility: hidden;
  white-space: normal;
  user-select: text;
}

.tooltip::before {
  content: '';
  position: absolute;
  left: 16px;
  top: -5px;
  width: 8px;
  height: 8px;
  background: var(--failure-surface-elevated);
  transform: rotate(45deg);
}

.tooltipBelow::before {
  top: -5px;
  bottom: auto;
  border-left: 1px solid color-mix(in srgb, var(--failure-red) 26%, var(--failure-line));
  border-top: 1px solid color-mix(in srgb, var(--failure-red) 26%, var(--failure-line));
}

.tooltipAbove::before {
  top: auto;
  bottom: -5px;
  border-right: 1px solid color-mix(in srgb, var(--failure-red) 26%, var(--failure-line));
  border-bottom: 1px solid color-mix(in srgb, var(--failure-red) 26%, var(--failure-line));
}

.tooltipOpen {
  opacity: 1;
  pointer-events: auto;
  transform: translateY(0);
  visibility: visible;
}

.copyButton {
  position: absolute;
  right: 8px;
  top: 8px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 1px solid color-mix(in srgb, var(--failure-line) 84%, transparent);
  border-radius: 6px;
  background: color-mix(in srgb, var(--failure-surface) 88%, transparent);
  color: var(--failure-muted);
  cursor: pointer;
}

.copyButton:hover,
.copyButton:focus-visible {
  border-color: color-mix(in srgb, var(--failure-accent) 36%, var(--failure-line));
  background: var(--failure-surface-hover);
  color: var(--failure-accent-strong);
}

.status {
  color: var(--failure-red);
  font-size: 11px;
  font-weight: 750;
  line-height: 1.2;
  white-space: nowrap;
}

.body {
  overflow-wrap: anywhere;
  color: var(--failure-ink);
  font-family: "Cascadia Mono", "SFMono-Regular", Consolas, monospace;
  white-space: pre-wrap;
}
</style>
