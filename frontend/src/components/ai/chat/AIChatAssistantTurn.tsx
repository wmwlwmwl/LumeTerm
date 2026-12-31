import { Bot } from 'lucide-react'
import type { ReactNode } from 'react'
import AIChatAssistantBodyPane from './AIChatAssistantBodyPane.tsx'
import AIChatErrorBlock from './AIChatErrorBlock.tsx'
import AIChatMessageActions from './AIChatMessageActions.tsx'
import AIChatReasoningBlock from './AIChatReasoningBlock.tsx'
import AIChatRequestStatusRow from './AIChatRequestStatusRow.tsx'
import AIChatToolSessionPane, { type AIChatToolSessionItem } from './AIChatToolSessionPane.tsx'
import Tiptop from '../../Tiptop.tsx'
import { useTranslation, type I18nKey } from '../../../i18n.ts'
import { writeClipboardText } from '../../../utils/terminalHelpers.ts'

const assistantTitleKey = 'AI'

interface AIChatAssistantTurnProps {
  assistant?: {
    id?: string;
    title?: string;
    time?: string;
    text?: string;
    streaming?: boolean;
    extra?: Record<string, unknown>;
  };
  reasoning?: Array<{ id: string; text?: string; duration?: string }>;
  tools?: AIChatToolSessionItem[];
  isLastAssistantTurn?: boolean;
  hasSubsequentAssistantMessage?: boolean;
  onDelete?: (id: string) => void;
  onRetry?: (id: string) => void;
  onSendUserMessage?: (text: string) => void;
  onPreviewRestore?: (artifactPath: string, targetTerminalId: string) => void;
  onPreviewDiffFetch?: (artifactPath: string, targetTerminalId: string) => void;
  onApplyRestore?: (artifactPath: string, targetTerminalId: string) => void;
  onRestoreToHere?: (artifactPath: string, targetTerminalId: string) => void;
  onReapplyRestore?: (artifactPath: string, targetTerminalId: string) => void;
  followupInteractionLocked?: boolean;
  perfMetricsText?: string;
  renderConversationStatusMetrics?: (assistantId: string) => ReactNode;
}

export default function AIChatAssistantTurn({ assistant, reasoning = [], tools = [], isLastAssistantTurn = false, hasSubsequentAssistantMessage = false, onDelete, onRetry, onSendUserMessage, onPreviewRestore, onPreviewDiffFetch, onApplyRestore, onRestoreToHere, onReapplyRestore, followupInteractionLocked = false, perfMetricsText = '', renderConversationStatusMetrics }: AIChatAssistantTurnProps) {
  const { t } = useTranslation()
  const title = assistant?.title || assistantTitleKey
  const time = assistant?.time || ''
  const assistantText = typeof assistant?.text === 'string' ? assistant.text.trim() : ''
  const assistantId = typeof assistant?.id === 'string' ? assistant.id : ''
  const hasReasoning = reasoning.length > 0
  const hasBody = Boolean(assistantText)
  const assistantErrorText = typeof assistant?.extra?.errorText === 'string' ? assistant.extra.errorText.trim() : ''
  const hasError = Boolean(assistantErrorText)
  const hasTools = tools.length > 0
  const completionItem = tools.find((item) => item?.kind === 'completion') || null
  const completionSummary = typeof completionItem?.summary === 'string' ? completionItem.summary.trim() : ''
  const completionResult = typeof completionItem?.result === 'string' ? completionItem.result.trim() : ''
  const completionCopyText = [completionSummary, completionResult].filter(Boolean).join('\n\n')
  const copyText = completionCopyText || assistantText
  const messageActions = [
    { key: 'retry', onClick: () => onRetry?.(assistantId) },
    { key: 'copy', disabled: !copyText, onClick: () => writeClipboardText(copyText) },
    { key: 'delete', onClick: () => onDelete?.(assistantId) },
  ]
  const handleCopyPerfMetrics = perfMetricsText
    ? () => navigator.clipboard.writeText(perfMetricsText).catch(() => {})
    : undefined
  const conversationStatusMetrics = renderConversationStatusMetrics ? renderConversationStatusMetrics(assistantId) : null

  const renderIdentityBadge = () => {
    const badge = (
      <span className="inline-flex h-[18px] w-[18px] shrink-0 items-center justify-center rounded-[5px] border border-accent-border bg-accent-dim text-accent">
        <Bot size={11} />
      </span>
    )
    if (!handleCopyPerfMetrics) {
      return badge
    }
    const label = t('复制本次发送耗时' as I18nKey)
    return (
      <Tiptop text={label}>
        <button
          type="button"
          aria-label={label}
          onClick={(event) => {
            event.stopPropagation()
            handleCopyPerfMetrics()
          }}
          className="inline-flex cursor-pointer items-center justify-center border-none bg-transparent p-0 leading-none"
        >
          {badge}
        </button>
      </Tiptop>
    )
  }

  return (
    <div className="grid w-full min-w-0 gap-2.5">
      <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs text-tertiary">
        {renderIdentityBadge()}
        {/* title 为动态文案（可能不在翻译表），t() 内部有兜底 */}
        <span className="font-semibold text-secondary">{t(title as I18nKey)}</span>
      </div>
      {hasError ? <AIChatErrorBlock text={assistantErrorText} /> : null}
      {hasReasoning ? (
        <div className="grid gap-2">
          {reasoning.map((item, index) => (
            <AIChatReasoningBlock
              key={item.id}
              text={item.text}
              duration={item.duration}
              isStreaming={Boolean(assistant?.streaming) && index === reasoning.length - 1}
              isLast={isLastAssistantTurn && index === reasoning.length - 1}
            />
          ))}
        </div>
      ) : null}
      {hasBody ? <AIChatAssistantBodyPane text={assistantText} isStreaming={Boolean(assistant?.streaming)} /> : null}
      {hasTools ? (
        <AIChatToolSessionPane items={tools} isLastAssistantTurn={isLastAssistantTurn} hasSubsequentAssistantMessage={hasSubsequentAssistantMessage} onSendUserMessage={onSendUserMessage} onPreviewRestore={onPreviewRestore} onPreviewDiffFetch={onPreviewDiffFetch} onApplyRestore={onApplyRestore} onRestoreToHere={onRestoreToHere} onReapplyRestore={onReapplyRestore} followupInteractionLocked={followupInteractionLocked} />
      ) : null}
      <div className="flow-root min-w-0 text-xs leading-5">
        {conversationStatusMetrics ?? <AIChatRequestStatusRow assistant={assistant} reasoning={reasoning} />}
        {time || !assistant?.streaming ? (
          <span className="float-right -my-1 ml-1.5 inline-flex items-center gap-2">
            {time ? <span className="text-tertiary">{time}</span> : null}
            {assistant?.streaming ? null : <AIChatMessageActions actions={messageActions} />}
          </span>
        ) : null}
      </div>
    </div>
  )
}
