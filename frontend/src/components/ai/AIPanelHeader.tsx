import { Columns2, House, MessagesSquare, Search, Settings } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from '../../i18n.ts'
import Tiptop from '../Tiptop.tsx'
import IconActionButton from './IconActionButton.tsx'

export function formatAIContextTokens(value: unknown) {
  const parsed = Number(value)
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return '0'
  }
  const rounded = Math.round(parsed)
  if (rounded >= 1e9) {
    return `${(rounded / 1e9).toFixed(2)}b`
  }
  if (rounded >= 1e6) {
    return `${(rounded / 1e6).toFixed(2)}m`
  }
  if (rounded >= 1e3) {
    return `${(rounded / 1e3).toFixed(2)}k`
  }
  return String(rounded)
}

interface AIPanelHeaderProps {
  showSettingsPanel: boolean
  onToggleSettings: () => void
  onGoHome: () => void
  showContextTokens?: boolean
  contextTokens?: number
  apiMessageCount?: number
  isCondensingContext?: boolean
  canCondenseContext?: boolean
  canQuickCondenseContext?: boolean
  canSummaryCondenseContext?: boolean
  onCondenseContext?: () => void
  onCondenseContextFullSummary?: () => void
  fullSummaryCondenseAvailable?: boolean
  showConversationActions?: boolean
  conversationSearchOpen?: boolean
  onOpenConversationSearch?: () => void
  onOpenConversationDiff?: () => void
}

const compactActionClassName = '@max-[440px]:w-6 @max-[440px]:h-6'

export default function AIPanelHeader({
  showSettingsPanel,
  onToggleSettings,
  onGoHome,
  showContextTokens = false,
  contextTokens = 0,
  apiMessageCount = 0,
  isCondensingContext = false,
  canCondenseContext = false,
  canQuickCondenseContext = false,
  canSummaryCondenseContext = false,
  onCondenseContext,
  onCondenseContextFullSummary,
  fullSummaryCondenseAvailable: _fullSummaryCondenseAvailable = false,
  showConversationActions = false,
  conversationSearchOpen = false,
  onOpenConversationSearch,
  onOpenConversationDiff,
}: AIPanelHeaderProps) {
  const { t } = useTranslation()
  const [condenseActionsVisible, setCondenseActionsVisible] = useState(false)
  const condenseCloseTimerRef = useRef(0)
  const contextTokenLabel = useMemo(() => formatAIContextTokens(contextTokens), [contextTokens])
  const normalizedApiMessageCount = Number.isFinite(Number(apiMessageCount)) && Number(apiMessageCount) > 0 ? Math.trunc(Number(apiMessageCount)) : 0
  const condenseButtonTooltip = isCondensingContext ? t('正在智能压缩上下文') : t('当前对话上下文 Token,点击压缩')
  const canOpenCondenseActions = Boolean(canCondenseContext || canQuickCondenseContext || canSummaryCondenseContext)
  const clearCondenseCloseTimer = () => {
    if (condenseCloseTimerRef.current) {
      window.clearTimeout(condenseCloseTimerRef.current)
      condenseCloseTimerRef.current = 0
    }
  }
  const showCondenseActions = () => {
    if (!canOpenCondenseActions) {
      return
    }
    clearCondenseCloseTimer()
    setCondenseActionsVisible(true)
  }
  const hideCondenseActionsWithDelay = () => {
    clearCondenseCloseTimer()
    condenseCloseTimerRef.current = window.setTimeout(() => {
      setCondenseActionsVisible(false)
      condenseCloseTimerRef.current = 0
    }, 180)
  }
  useEffect(() => () => {
    clearCondenseCloseTimer()
  }, [])
  const handleTriggerQuickCondense = () => {
    if (!canQuickCondenseContext) {
      return
    }
    setCondenseActionsVisible(false)
    onCondenseContext?.()
  }
  const handleTriggerFullSummaryCondense = () => {
    if (!canSummaryCondenseContext) {
      return
    }
    setCondenseActionsVisible(false)
    onCondenseContextFullSummary?.()
  }
  const handleCondenseButtonClick = () => {
    if (canQuickCondenseContext) {
      handleTriggerQuickCondense()
      return
    }
    if (canSummaryCondenseContext) {
      clearCondenseCloseTimer()
      setCondenseActionsVisible((current) => !current)
    }
  }

  return (
    <div className="@container h-[54px] border-b border-line bg-raised shrink-0">
      <div className="h-full px-3.5 grid grid-cols-[minmax(0,1fr)_auto_minmax(max-content,1fr)] items-center gap-2.5 @max-[440px]:gap-1.5">
      <div className="flex items-center gap-1 min-w-0">
        <div className="text-md font-bold text-primary tracking-[0.2px]">{t('AI')}</div>
      </div>
      {showContextTokens ? (
        <div className="justify-self-center inline-flex items-center gap-1.5 @max-[440px]:gap-1 min-w-0 max-w-full">
          <div
            className="relative inline-flex items-center"
            onMouseEnter={showCondenseActions}
            onMouseLeave={hideCondenseActionsWithDelay}
            onFocus={showCondenseActions}
            onBlur={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget as Node)) {
                hideCondenseActionsWithDelay()
              }
            }}
          >
            <Tiptop text={condenseButtonTooltip} placement="top">
              <button
                type="button"
                aria-label={condenseButtonTooltip}
                disabled={!canOpenCondenseActions}
                onClick={handleCondenseButtonClick}
                className={`inline-flex items-center justify-center w-fit min-w-0 max-w-full h-7 px-2.5 @max-[440px]:px-1.5 rounded-[var(--radius-sm)] border text-sm font-bold transition-colors duration-[80ms] whitespace-nowrap leading-none tabular-nums ${
                  isCondensingContext
                    ? 'border-accent-border bg-accent-dim text-accent'
                    : 'border-line bg-transparent text-secondary'
                } ${canOpenCondenseActions || isCondensingContext ? '' : 'opacity-60'}`}
              >
                {contextTokenLabel}
              </button>
            </Tiptop>
            {condenseActionsVisible && canOpenCondenseActions ? (
              <div
                className="absolute top-[calc(100%+2px)] left-1/2 -translate-x-1/2 grid gap-1.5 min-w-[156px] p-2 rounded-[var(--radius-md)] border border-line bg-raised shadow-[0_12px_28px_rgba(0,0,0,0.18)] z-20"
                onMouseEnter={showCondenseActions}
                onMouseLeave={hideCondenseActionsWithDelay}
              >
                <button
                  type="button"
                  onClick={handleTriggerQuickCondense}
                  disabled={!canQuickCondenseContext}
                  className={`h-[30px] px-2.5 rounded-[var(--radius-sm)] border border-accent-border bg-accent-dim text-accent text-sm font-bold whitespace-nowrap transition-colors duration-[80ms] ${
                    canQuickCondenseContext ? 'cursor-pointer' : 'cursor-not-allowed opacity-45'
                  }`}
                >
                  {t('快速智能压缩')}
                </button>
                <button
                  type="button"
                  onClick={handleTriggerFullSummaryCondense}
                  disabled={!canSummaryCondenseContext}
                  className={`h-[30px] px-2.5 rounded-[var(--radius-sm)] border border-line bg-transparent text-secondary text-sm font-bold whitespace-nowrap transition-colors duration-[80ms] ${
                    canSummaryCondenseContext ? 'cursor-pointer' : 'cursor-not-allowed opacity-45'
                  }`}
                >
                  {t('全量摘要压缩')}
                </button>
              </div>
            ) : null}
          </div>
          <Tiptop text={t('当前对话节点数')} placement="top">
            <span
              aria-label={t('当前对话节点数')}
              className="inline-flex items-center justify-center gap-1 w-fit min-w-0 h-7 px-2.5 @max-[440px]:px-1.5 rounded-[var(--radius-sm)] border border-line bg-transparent text-secondary text-sm font-bold whitespace-nowrap leading-none tabular-nums cursor-default select-none"
            >
              <MessagesSquare size={12} />
              <span>{normalizedApiMessageCount}</span>
            </span>
          </Tiptop>
        </div>
      ) : (
        <div />
      )}
      <div className="justify-self-end flex items-center gap-1.5 @max-[440px]:gap-1">
        {showConversationActions ? (
          <>
            <IconActionButton title={t('当前对话搜索')} active={conversationSearchOpen} onClick={onOpenConversationSearch} className={compactActionClassName}>
              <Search size={16} />
            </IconActionButton>
            <IconActionButton title={t('当前对话文件变更')} onClick={onOpenConversationDiff} className={compactActionClassName}>
              <Columns2 size={16} />
            </IconActionButton>
          </>
        ) : null}
        <IconActionButton title={t('返回主页')} onClick={onGoHome} className={compactActionClassName}>
          <House size={16} />
        </IconActionButton>
        <IconActionButton title={showSettingsPanel ? t('关闭设置面板') : t('打开设置面板')} active={showSettingsPanel} onClick={onToggleSettings} className={compactActionClassName}>
          <Settings size={16} />
        </IconActionButton>
      </div>
      </div>
    </div>
  )
}
