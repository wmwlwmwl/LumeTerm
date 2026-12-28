import { useEffect, useState } from 'react'
import { Check, CircleAlert, Clipboard, RefreshCw, SquarePen, Trash2, type LucideIcon } from 'lucide-react'
import { t, type I18nKey } from '../../../i18n.ts'
import { cn } from '../../../utils/cn.ts'
import Tiptop from '../../Tiptop.tsx'

interface ActionSpec {
  icon: LucideIcon
  title: string
}

const actionMap: Record<string, ActionSpec> = {
  retry: { icon: RefreshCw, title: '重试' },
  copy: { icon: Clipboard, title: '复制' },
  edit: { icon: SquarePen, title: '编辑' },
  delete: { icon: Trash2, title: '删除' },
}

/** 操作按钮（字符串 = 内置动作 key，对象 = 自定义动作） */
export interface MessageAction {
  key?: string
  icon?: LucideIcon
  title?: string
  disabled?: boolean
  onClick?: () => void | Promise<void>
}

interface AIChatMessageActionsProps {
  actions?: Array<string | MessageAction>
  style?: React.CSSProperties
}

export default function AIChatMessageActions({ actions = [], style }: AIChatMessageActionsProps) {
  const [copyFeedback, setCopyFeedback] = useState<{ success: boolean } | null>(null)
  const copyFeedbackText = copyFeedback && t(copyFeedback.success ? '已复制' : '复制失败')

  useEffect(() => {
    if (!copyFeedback) return
    const timer = window.setTimeout(() => setCopyFeedback(null), 2000)
    return () => window.clearTimeout(timer)
  }, [copyFeedback])

  return (
    <div style={style} className="flex items-center gap-1.5">
      <span role="status" className="sr-only">{copyFeedbackText}</span>
      {actions.map((action) => {
        const normalizedAction = typeof action === 'string'
          ? { key: action, ...actionMap[action] }
          : { ...(action?.key ? actionMap[action.key] : undefined), ...action }

        if (!normalizedAction?.icon || !normalizedAction?.key) {
          return null
        }

        const isCopy = normalizedAction.key === 'copy'
        const feedback = isCopy ? copyFeedback : null
        const Icon = feedback ? (feedback.success ? Check : CircleAlert) : normalizedAction.icon
        const isDisabled = normalizedAction.disabled === true
        // title 来自 actionMap 或调用方自定义文案（动态 key），t() 内部有兜底
        const label = t((normalizedAction.title ?? '') as I18nKey)
        return (
          <Tiptop key={normalizedAction.key} text={feedback ? copyFeedbackText : label} forceVisible={feedback !== null}>
            <button
              type="button"
              aria-label={label}
              disabled={isDisabled}
              onClick={async (event) => {
                event.stopPropagation()
                if (isDisabled || !normalizedAction.onClick) return
                if (!isCopy) {
                  normalizedAction.onClick()
                  return
                }
                setCopyFeedback(null)
                try {
                  await normalizedAction.onClick()
                  setCopyFeedback({ success: true })
                } catch {
                  setCopyFeedback({ success: false })
                }
              }}
              className={cn(
                'inline-flex h-7 w-7 items-center justify-center rounded-md border border-transparent bg-transparent [transition:var(--transition)]',
                feedback ? (feedback.success ? 'text-success' : 'text-danger') : 'text-muted hover:bg-[rgba(var(--accent-rgb),0.10)] hover:text-accent',
                isDisabled ? 'cursor-not-allowed opacity-45' : 'cursor-pointer',
              )}
            >
              <Icon size={14} />
            </button>
          </Tiptop>
        )
      })}
    </div>
  )
}
