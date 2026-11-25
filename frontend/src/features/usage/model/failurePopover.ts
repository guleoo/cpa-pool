import type { CSSProperties } from 'vue'

const VIEWPORT_MARGIN = 12
const TOOLTIP_OFFSET = 8
const TOOLTIP_MAX_WIDTH = 420
const TOOLTIP_MAX_HEIGHT = 240

export function failurePopoverPosition(
  rect: Pick<DOMRect, 'left' | 'top' | 'bottom'>,
  viewportWidth: number,
  viewportHeight: number,
): { placement: 'above' | 'below'; style: CSSProperties } {
  const maxWidth = Math.max(220, Math.min(TOOLTIP_MAX_WIDTH, Math.max(0, viewportWidth - VIEWPORT_MARGIN * 2)))
  const left = Math.min(Math.max(rect.left, VIEWPORT_MARGIN), Math.max(VIEWPORT_MARGIN, viewportWidth - maxWidth - VIEWPORT_MARGIN))
  const spaceBelow = viewportHeight - rect.bottom - VIEWPORT_MARGIN - TOOLTIP_OFFSET
  const spaceAbove = rect.top - VIEWPORT_MARGIN - TOOLTIP_OFFSET
  const placement = spaceBelow >= TOOLTIP_MAX_HEIGHT || spaceBelow >= spaceAbove ? 'below' : 'above'
  const maxHeight = Math.min(TOOLTIP_MAX_HEIGHT, Math.max(0, placement === 'below' ? spaceBelow : spaceAbove))
  const style: CSSProperties = { left: `${left}px`, maxHeight: `${maxHeight}px`, maxWidth: `${maxWidth}px` }
  return placement === 'below'
    ? { placement, style: { ...style, top: `${rect.bottom + TOOLTIP_OFFSET}px` } }
    : { placement, style: { ...style, bottom: `${viewportHeight - rect.top + TOOLTIP_OFFSET}px` } }
}
