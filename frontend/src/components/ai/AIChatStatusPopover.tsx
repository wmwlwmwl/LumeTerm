// AI 对话状态栏的点击式统计浮层。
//
// 与 Tiptop（纯 hover 提示、bubble 不接收指针事件）不同：这里点击触发器切换，内容可选中复制。
// 面板走 body 门户 + fixed 定位，默认弹在触发器上方，上方空间不足时翻到下方，横向按视口夹紧；
// 外部 pointerdown / Esc / 窗口失焦 / 页面隐藏时关闭，同一时刻只保留一个浮层（模块级单例）。
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useOverlayScrollLock } from '../../hooks/useOverlayScrollLock.ts'

interface AIChatStatusPopoverProps {
  /** 浮层内容 */
  content: ReactNode
  /** 触发器内容（状态栏里的指标文本） */
  children: ReactNode
  ariaLabel?: string
}

interface AIChatStatusPopoverPosition {
  left: number
  top: number
  placement: 'top' | 'bottom'
}

const POPOVER_MARGIN = 8
const POPOVER_GAP = 6

// 当前打开的浮层的关闭函数：新开一个时先关掉旧的
let closeActiveAIChatStatusPopover: (() => void) | null = null

export default function AIChatStatusPopover({ content, children, ariaLabel }: AIChatStatusPopoverProps) {
  const triggerRef = useRef<HTMLDivElement | null>(null)
  const panelRef = useRef<HTMLDivElement | null>(null)
  const panelId = useId()
  const hasFocusedPanelRef = useRef(false)
  const [open, setOpen] = useState(false)
  const [position, setPosition] = useState<AIChatStatusPopoverPosition | null>(null)
  // portal 到 body 的弹层：Linux WebKitGTK 下防止背景滚动条穿透（见 useOverlayScrollLock）
  useOverlayScrollLock(open)

  const close = useCallback((restoreFocus = false) => {
    setOpen(false)
    if (restoreFocus) {
      triggerRef.current?.focus({ preventScroll: true })
    }
  }, [])

  // 卸载时若仍是当前打开的浮层，释放单例引用，避免下次打开去调一个已卸载组件的 close
  useEffect(() => () => {
    if (closeActiveAIChatStatusPopover === close) {
      closeActiveAIChatStatusPopover = null
    }
  }, [close])

  const toggle = useCallback(() => {
    if (open) {
      close(true)
      if (closeActiveAIChatStatusPopover === close) {
        closeActiveAIChatStatusPopover = null
      }
      return
    }
    closeActiveAIChatStatusPopover?.()
    closeActiveAIChatStatusPopover = close
    setOpen(true)
  }, [close, open])

  const updatePosition = useCallback(() => {
    const trigger = triggerRef.current
    const rect = trigger?.getBoundingClientRect()
    if (!trigger || !rect) {
      setPosition(null)
      return
    }
    // 触发器随对话列表滚动、被滚动容器/顶栏/composer 遮住或裁剪后不再跟随，直接关闭，避免浮层悬空。
    // 用命中测试而不是视口边界：被祖先 overflow 裁剪时 rect 仍可能在视口内。
    const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)
    if (!hit || !trigger.contains(hit)) {
      close()
      return
    }
    // 首次渲染面板还没挂载，宽度按 0 处理（居中不夹紧），挂载后的下一轮 layout effect 再修正
    const panelWidth = panelRef.current?.offsetWidth ?? 0
    const panelHeight = panelRef.current?.offsetHeight ?? 0
    const centered = rect.left + rect.width / 2
    const halfWidth = panelWidth / 2
    const left = panelWidth > 0
      ? Math.max(POPOVER_MARGIN + halfWidth, Math.min(centered, window.innerWidth - POPOVER_MARGIN - halfWidth))
      : centered
    const roomAbove = rect.top - POPOVER_MARGIN
    const roomBelow = window.innerHeight - rect.bottom - POPOVER_MARGIN
    const placement: AIChatStatusPopoverPosition['placement'] = panelHeight > 0 && panelHeight + POPOVER_GAP > roomAbove && roomBelow > roomAbove ? 'bottom' : 'top'
    const next: AIChatStatusPopoverPosition = {
      left: Math.round(left),
      top: Math.round(placement === 'top' ? rect.top - POPOVER_GAP : rect.bottom + POPOVER_GAP),
      placement,
    }
    // 位置没变就返回旧值，避免 layout effect → setState → 重渲染 → layout effect 的循环
    setPosition((previous) => (
      previous && previous.left === next.left && previous.top === next.top && previous.placement === next.placement
        ? previous
        : next
    ))
  }, [close])

  // 打开期间每次渲染后都重新定位：内容随流式指标变化导致面板尺寸改变时跟随
  useLayoutEffect(() => {
    if (open) {
      updatePosition()
    }
  })

  // 打开后把焦点移入弹层（非模态、无焦点陷阱），关闭后重置，下次打开再聚焦一次
  useEffect(() => {
    if (!open) {
      hasFocusedPanelRef.current = false
      return
    }
    if (hasFocusedPanelRef.current) {
      return
    }
    const panel = panelRef.current
    if (!panel) {
      return
    }
    hasFocusedPanelRef.current = true
    panel.focus({ preventScroll: true })
  }, [open, position])

  useEffect(() => {
    if (!open) {
      return undefined
    }
    const isInside = (target: Node | null) => {
      const trigger = triggerRef.current
      const panel = panelRef.current
      return Boolean((trigger && target && trigger.contains(target)) || (panel && target && panel.contains(target)))
    }
    const onPointerDown = (event: PointerEvent) => {
      if (!isInside(event.target as Node | null)) {
        close()
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        close(true)
      }
    }
    const onWindowBlur = () => close()
    const onVisibilityChange = () => {
      if (document.hidden) {
        close()
      }
    }
    // capture：即使子元素 stopPropagation 也能收到
    document.addEventListener('pointerdown', onPointerDown, true)
    document.addEventListener('keydown', onKeyDown, true)
    document.addEventListener('scroll', updatePosition, true)
    window.addEventListener('resize', updatePosition)
    window.addEventListener('blur', onWindowBlur)
    document.addEventListener('visibilitychange', onVisibilityChange)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown, true)
      document.removeEventListener('keydown', onKeyDown, true)
      document.removeEventListener('scroll', updatePosition, true)
      window.removeEventListener('resize', updatePosition)
      window.removeEventListener('blur', onWindowBlur)
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [close, open, updatePosition])

  return (
    <>
      <div
        ref={triggerRef}
        role="button"
        tabIndex={0}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        aria-label={ariaLabel}
        className="ai-chat-status-trigger inline-flex max-w-full cursor-pointer items-center rounded-[var(--radius-sm)] align-middle"
        onClick={toggle}
        onKeyDown={(event) => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault()
            toggle()
          }
        }}
      >
        {children}
      </div>
      {open && position && typeof document !== 'undefined'
        ? createPortal(
            <div
              ref={panelRef}
              id={panelId}
              role="dialog"
              aria-label={ariaLabel}
              tabIndex={-1}
              className="ai-chat-status-popover box-border w-max min-w-[15rem] max-w-[calc(100vw-16px)] rounded-[var(--radius-md)] border border-line bg-overlay p-2 text-xs text-primary shadow-[var(--shadow-md)] outline-none"
              style={{
                position: 'fixed',
                left: position.left,
                top: position.top,
                transform: position.placement === 'top' ? 'translate(-50%, -100%)' : 'translate(-50%, 0)',
              }}
            >
              {content}
            </div>,
            document.body,
          )
        : null}
    </>
  )
}

/** 浮层标题行：左侧图标 + 标题，右侧突出显示的汇总值，下方细分隔线 */
export function AIChatStatusPopoverHeader({ icon, title, value }: { icon?: ReactNode; title: ReactNode; value?: ReactNode }) {
  return (
    <div className="mb-1.5 flex items-center justify-between gap-6 border-b border-line pb-1.5 font-semibold">
      <span className="inline-flex min-w-0 items-center gap-1.5">
        {icon}
        {title}
      </span>
      {value ? <span className="whitespace-nowrap tabular-nums">{value}</span> : null}
    </div>
  )
}

/** 明细行：左侧标签（可选色点），右侧数值 */
export function AIChatStatusPopoverRow({ label, value, dot }: { label: ReactNode; value: ReactNode; dot?: string }) {
  return (
    <div className="flex items-center justify-between gap-6 py-[3px]">
      <span className="inline-flex min-w-0 items-center gap-1.5 text-secondary">
        {dot ? (
          <span aria-hidden="true" className="inline-block h-2 w-2 shrink-0 rounded-[2px]" style={{ background: dot }} />
        ) : null}
        {label}
      </span>
      <span className="whitespace-nowrap tabular-nums">{value}</span>
    </div>
  )
}

/** 细进度条（如上下文占用） */
export function AIChatStatusPopoverProgress({ percent, color }: { percent: number; color: string }) {
  const width = Math.max(0, Math.min(100, percent))
  return (
    <div aria-hidden="true" className="my-1.5 h-1 w-full overflow-hidden rounded-full bg-line">
      <div className="h-full rounded-full" style={{ width: `${width}%`, background: color }} />
    </div>
  )
}
