import { ChevronDown } from 'lucide-react';
import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Virtuoso, type VirtuosoHandle } from 'react-virtuoso';
import { useTranslation } from '../../../i18n.ts';
import { Z } from '../../../constants/zIndex.ts';
import { cn } from '../../../utils/cn.ts';
import { groupConversationMessagesIncremental, type AIConversationGrouping } from './aiChatMessageTopology.ts';
import {
  getAIChatMessageEntryAnimationClass,
  getEntryKey,
  getLastAssistantTurnIndex,
  hasSubsequentAssistantTurn,
  resolveSendPerfMetrics,
  type ConversationHandlers,
  type GroupedConversationEntry,
} from './conversation/conversationTypes.ts';
import { collectNewEntryKeys } from './conversation/conversationEntryKeys.ts';
import { areConversationEntriesEqual } from './conversation/conversationEntryCompare.ts';
import { renderGroupedEntry } from './conversation/AIChatGroupedEntryRenderer.tsx';
import AIChatMessageDotNav, { type UserMessageNavEntry } from './conversation/AIChatMessageDotNav.tsx';
import { useConversationScroll } from './conversation/useConversationScroll.ts';

export type { GroupedConversationEntry } from './conversation/conversationTypes.ts';

const EMPTY_MESSAGES: unknown[] = [];

interface ConversationRowProps {
  entry: GroupedConversationEntry;
  entryKey: string;
  isFirst: boolean;
  isLast: boolean;
  isLastAssistantTurn: boolean;
  hasSubsequentAssistantMessage: boolean;
  isFirstUserMessage: boolean;
  isHighlighted: boolean;
  animating: boolean;
  isEditingTarget: boolean;
  perfMetricsText: string;
  handlers: ConversationHandlers;
  onAnimationEnd: (entryKey: string) => void;
}

const ConversationRow = memo(function ConversationRow({
  entry,
  entryKey,
  isFirst,
  isLast,
  isLastAssistantTurn,
  hasSubsequentAssistantMessage,
  isFirstUserMessage,
  isHighlighted,
  animating,
  isEditingTarget,
  perfMetricsText,
  handlers,
  onAnimationEnd,
}: ConversationRowProps) {
  const entryAnimClass = getAIChatMessageEntryAnimationClass(entry, animating);
  return (
    <div
      onAnimationEnd={(event) => {
        if (event.target !== event.currentTarget) {
          return;
        }
        onAnimationEnd(entryKey);
      }}
      className={cn(
        '[direction:ltr] rounded-[14px] px-3.5',
        isFirst ? 'pt-3.5' : '',
        isLast ? 'pb-[18px]' : 'pb-3',
        isHighlighted
          ? 'animate-[ai-chat-message-flash_0.72s_ease-in-out_4] bg-[rgba(var(--accent-rgb),0.08)]'
          : cn(entryAnimClass, 'bg-transparent'),
        '[transition:background_180ms_ease,box-shadow_180ms_ease]',
      )}>
      {renderGroupedEntry(entry, { ...handlers, isEditingTarget }, {
        isLastAssistantTurn,
        hasSubsequentAssistantMessage,
        isFirstUserMessage,
        perfMetricsText,
      })}
    </div>
  );
}, (prev, next) => (
  prev.entryKey === next.entryKey
  && prev.isFirst === next.isFirst
  && prev.isLast === next.isLast
  && prev.isLastAssistantTurn === next.isLastAssistantTurn
  && prev.hasSubsequentAssistantMessage === next.hasSubsequentAssistantMessage
  && prev.isFirstUserMessage === next.isFirstUserMessage
  && prev.isHighlighted === next.isHighlighted
  && prev.animating === next.animating
  && prev.isEditingTarget === next.isEditingTarget
  && prev.perfMetricsText === next.perfMetricsText
  && prev.handlers === next.handlers
  && prev.onAnimationEnd === next.onAnimationEnd
  && areConversationEntriesEqual(prev.entry, next.entry)
));

export interface AIChatConversationProps {
  messages?: unknown[];
  sessionId?: string;
  terminalId?: string;
  conversationId?: string;
  tabId?: string;
  onSendUserMessage?: (text: string) => void;
  onRetryUserMessage?: (id: string, text: string, images: string[]) => void;
  onRetryAssistantMessage?: (id: string) => void;
  onEditUserMessage?: (id: string, text: string, images: string[]) => void;
  onDeleteMessage?: (id: string) => void;
  onPreviewRestore?: (artifactPath: string, targetTerminalId: string) => void;
  onPreviewDiffFetch?: (artifactPath: string, targetTerminalId: string) => void;
  onApplyRestore?: (artifactPath: string, targetTerminalId: string) => void;
  onRestoreToHere?: (artifactPath: string, targetTerminalId: string) => void;
  onReapplyRestore?: (artifactPath: string, targetTerminalId: string) => void;
  followupInteractionLocked?: boolean;
  messageNavEnabled?: boolean;
  side?: string;
  scrollToBottomSignal?: number;
  sendPerfMetricsRef?: { current: Map<string, unknown> | null } | null;
  editingTargetMessageId?: string;
  renderConversationStatusMetrics?: (assistantId: string) => ReactNode;
}

function AIChatConversation({
  messages = EMPTY_MESSAGES,
  sessionId = '',
  terminalId = '',
  conversationId = '',
  tabId = '',
  onSendUserMessage,
  onRetryUserMessage,
  onRetryAssistantMessage,
  onEditUserMessage,
  onDeleteMessage,
  onPreviewRestore,
  onPreviewDiffFetch,
  onApplyRestore,
  onRestoreToHere,
  onReapplyRestore,
  followupInteractionLocked = false,
  messageNavEnabled = true,
  side = 'right',
  scrollToBottomSignal = 0,
  sendPerfMetricsRef = null,
  editingTargetMessageId = '',
  renderConversationStatusMetrics,
}: AIChatConversationProps) {
  const { t } = useTranslation();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const virtuosoRef = useRef<VirtuosoHandle | null>(null);
  const scrollerElementRef = useRef<HTMLElement | null>(null);
  const isLeftSide = side !== 'left';

  const conversationGroupingRef = useRef<AIConversationGrouping | null>(null);
  const groupedMessages = useMemo(() => {
    const grouping = groupConversationMessagesIncremental(conversationGroupingRef.current, messages);
    conversationGroupingRef.current = grouping;
    return grouping.groups as GroupedConversationEntry[];
  }, [messages]);
  const lastAssistantTurnIndex = useMemo(() => getLastAssistantTurnIndex(groupedMessages), [groupedMessages]);
  const firstUserMessageIndex = useMemo(() => groupedMessages.findIndex((entry) => entry?.type === 'user'), [groupedMessages]);
  const rowHandlers = useMemo<ConversationHandlers>(() => ({
    onSendUserMessage,
    onRetryUserMessage,
    onRetryAssistantMessage,
    onEditUserMessage,
    onDeleteMessage,
    onPreviewRestore,
    onPreviewDiffFetch,
    onApplyRestore,
    onRestoreToHere,
    onReapplyRestore,
    followupInteractionLocked,
    sendPerfMetricsRef,
    renderConversationStatusMetrics,
  }), [onSendUserMessage, onRetryUserMessage, onRetryAssistantMessage, onEditUserMessage, onDeleteMessage, onPreviewRestore, onPreviewDiffFetch, onApplyRestore, onRestoreToHere, onReapplyRestore, followupInteractionLocked, sendPerfMetricsRef, renderConversationStatusMetrics]);

  const userMessageEntries = useMemo(() => {
    const result: UserMessageNavEntry[] = [];
    groupedMessages.forEach((entry, idx) => {
      if (entry?.type === 'user' && entry.message) {
        result.push({ entry, index: idx });
      }
    });
    return result;
  }, [groupedMessages]);

  // 圆点导航"当前位置"点亮：可视区内最靠下的用户消息；没有则取其上方最近的一条。
  // ponytail: rangeChanged 含 overscan（increaseViewportBy 1200/800px），点位最多偏差约一屏，
  // 如需精确可改用 scrollTop + 条目高度换算
  const [activeNavIndex, setActiveNavIndex] = useState(-1);
  const seenEntryKeysRef = useRef<{ conversationId: string; keys: Set<string> }>({ conversationId: '', keys: new Set() });
  const [animatingEntryKeys, setAnimatingEntryKeys] = useState<Set<string>>(() => new Set());
  const handleRowAnimationEnd = useCallback((entryKey: string) => {
    setAnimatingEntryKeys((current) => {
      if (!current.has(entryKey)) {
        return current;
      }
      const next = new Set(current);
      next.delete(entryKey);
      return next;
    });
  }, []);

  // 只给本次新增的条目播放入场动画：Virtuoso 滚动时会重新挂载条目，不能按挂载重播
  useEffect(() => {
    const currentKeys = groupedMessages.map((entry, index) => getEntryKey(entry, index));
    const previous = seenEntryKeysRef.current;
    const isNewConversation = previous.conversationId !== conversationId;
    const seenKeys = isNewConversation ? new Set<string>() : previous.keys;
    const freshKeys = collectNewEntryKeys(groupedMessages, seenKeys);
    seenEntryKeysRef.current = { conversationId, keys: new Set(currentKeys) };
    if (isNewConversation) {
      setAnimatingEntryKeys(new Set(freshKeys));
      return;
    }
    if (freshKeys.length === 0) {
      return;
    }
    setAnimatingEntryKeys((current) => {
      const next = new Set(current);
      freshKeys.forEach((key) => next.add(key));
      return next;
    });
  }, [groupedMessages, conversationId]);
  const handleRangeChanged = useCallback(({ startIndex, endIndex }: { startIndex: number; endIndex: number }) => {
    let next = -1;
    for (let i = Math.min(endIndex, groupedMessages.length - 1); i >= startIndex; i -= 1) {
      if (groupedMessages[i]?.type === 'user') {
        next = i;
        break;
      }
    }
    if (next < 0) {
      for (let i = Math.min(startIndex, groupedMessages.length - 1) - 1; i >= 0; i -= 1) {
        if (groupedMessages[i]?.type === 'user') {
          next = i;
          break;
        }
      }
    }
    setActiveNavIndex((prev) => (prev === next ? prev : next));
  }, [groupedMessages]);

  const {
    followIntentRef,
    isScrollbarDraggingRef,
    showScrollToBottom,
    setShowScrollToBottom,
    highlightedEntryKey,
    setHighlightedEntryKey,
    suspendFollow,
    handleJumpToUserMessage,
    handleScrollToBottom,
    handleTotalListHeightChanged,
    isContentHeightSettling,
    handleUserWheelCapture,
    handleUserTouchStartCapture,
    handleUserTouchMoveCapture,
    handleUserTouchEndCapture,
    handlePointerDownCapture,
    handleKeyDownCapture,
  } = useConversationScroll({
    groupedMessages,
    conversationId,
    scrollToBottomSignal,
    containerRef,
    virtuosoRef,
    scrollerElementRef,
  });

  useEffect(() => {
    const handleLocateConversationDiffItem = (event: Event) => {
      const detail = (event as CustomEvent).detail as Record<string, unknown> | undefined;
      const targetSessionId = typeof detail?.sessionId === 'string' ? detail.sessionId.trim() : '';
      const targetTerminalId = typeof detail?.terminalId === 'string' ? detail.terminalId.trim() : '';
      const targetTabId = typeof detail?.tabId === 'string' ? detail.tabId.trim() : '';
      const targetMessageId = typeof detail?.messageId === 'string' ? detail.messageId.trim() : '';
      if (!targetMessageId) {
        return;
      }
      if (targetSessionId && targetSessionId !== sessionId) {
        return;
      }
      if (targetTerminalId && targetTerminalId !== terminalId) {
        return;
      }
      if (targetTabId && targetTabId !== tabId) {
        return;
      }

      const targetIndex = groupedMessages.findIndex((entry) => {
        if (!entry || typeof entry !== 'object') {
          return false;
        }
        if (entry.type === 'assistant-turn') {
          if (entry.assistant?.id === targetMessageId || entry.turnId === targetMessageId) {
            return true;
          }
          return Array.isArray(entry.tools) && entry.tools.some((tool) => tool?.id === targetMessageId);
        }
        if (entry.type === 'user' || entry.type === 'reasoning' || entry.type === 'context-condense') {
          return entry.message?.id === targetMessageId;
        }
        if (entry.type === 'tool-session') {
          return Array.isArray(entry.tools) && entry.tools.some((tool) => tool?.id === targetMessageId);
        }
        return false;
      });

      if (targetIndex < 0) {
        return;
      }

      const targetEntry = groupedMessages[targetIndex];
      const targetEntryKey = getEntryKey(targetEntry, targetIndex);
      suspendFollow();
      if (typeof virtuosoRef.current?.scrollToIndex === 'function') {
        virtuosoRef.current.scrollToIndex({
          index: targetIndex,
          align: 'center',
          behavior: 'smooth',
        });
      } else {
        virtuosoRef.current?.scrollTo?.({
          top: Number.MAX_SAFE_INTEGER,
          behavior: 'smooth',
        });
      }
      setHighlightedEntryKey(targetEntryKey);
    };

    window.addEventListener('ai-conversation-diff-locate', handleLocateConversationDiffItem);
    return () => {
      window.removeEventListener('ai-conversation-diff-locate', handleLocateConversationDiffItem);
    };
  }, [groupedMessages, sessionId, suspendFollow, tabId, terminalId, setHighlightedEntryKey]);

  const renderItemContent = useCallback((index: number, entry: GroupedConversationEntry) => {
    const entryKey = getEntryKey(entry, index);
    const isEditingTargetEntry = entry?.type === 'user' && typeof entry?.message?.id === 'string' && entry.message.id.trim() && entry.message.id.trim() === editingTargetMessageId;
    const perfMetricsMessageId = entry?.type === 'user' ? entry.message?.id : (entry?.type === 'assistant-turn' ? entry.assistant?.id : '');
    const perfMetricsText = resolveSendPerfMetrics(sendPerfMetricsRef, perfMetricsMessageId);
    return (
      <ConversationRow
        entry={entry}
        entryKey={entryKey}
        isFirst={index === 0}
        isLast={index === groupedMessages.length - 1}
        isLastAssistantTurn={index === lastAssistantTurnIndex}
        hasSubsequentAssistantMessage={hasSubsequentAssistantTurn(groupedMessages, index)}
        isFirstUserMessage={index === firstUserMessageIndex}
        isHighlighted={highlightedEntryKey === entryKey}
        animating={animatingEntryKeys.has(entryKey)}
        isEditingTarget={Boolean(isEditingTargetEntry)}
        perfMetricsText={perfMetricsText}
        handlers={rowHandlers}
        onAnimationEnd={handleRowAnimationEnd}
      />
    );
  }, [animatingEntryKeys, editingTargetMessageId, firstUserMessageIndex, groupedMessages, handleRowAnimationEnd, highlightedEntryKey, lastAssistantTurnIndex, rowHandlers, sendPerfMetricsRef]);

  if (groupedMessages.length === 0) {
    return (
      <div className="flex h-full min-h-0 flex-1 items-center justify-center bg-transparent p-5">
        <div className="max-w-[260px] text-center text-sm leading-[1.8] text-tertiary">
          {t('选择供应商并发送消息后，AI会在这里按真实流式顺序输出内容。')}
        </div>
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      onWheelCapture={handleUserWheelCapture}
      onTouchStartCapture={handleUserTouchStartCapture}
      onTouchMoveCapture={handleUserTouchMoveCapture}
      onTouchEndCapture={handleUserTouchEndCapture}
      onTouchCancelCapture={handleUserTouchEndCapture}
      onPointerDownCapture={handlePointerDownCapture}
      onKeyDownCapture={handleKeyDownCapture}
      className="relative min-h-0 h-full flex-1 overflow-x-hidden bg-transparent">
      <Virtuoso
        ref={virtuosoRef}
        scrollerRef={(element) => {
          scrollerElementRef.current = element instanceof HTMLElement ? element : null;
          if (element instanceof HTMLElement) {
            element.style.overflowX = 'hidden';
            element.style.direction = isLeftSide ? 'rtl' : 'ltr';
          }
        }}
        // 滚动条内缩 8px（rtl 时在左、ltr 时在右，均为窗口边缘侧），与窗口缩放抓握带完全错开：
        // 抓握带 [0,8) 可缩放，滚动条 [8,14) 可拖拽，互不抢占
        style={{ height: '100%', overflowX: 'hidden', marginInlineEnd: 8 }}
        data={groupedMessages}
        alignToBottom={false}
        increaseViewportBy={{ top: 1200, bottom: 800 }}
        initialTopMostItemIndex={{ index: Math.max(groupedMessages.length - 1, 0), align: 'end' }}
        atBottomThreshold={24}
        totalListHeightChanged={handleTotalListHeightChanged}
        rangeChanged={handleRangeChanged}
        followOutput={() => (followIntentRef.current ? 'auto' : false)}
        atBottomStateChange={(isAtBottom) => {
          if (isAtBottom && !isScrollbarDraggingRef.current && !isContentHeightSettling()) {
            followIntentRef.current = true;
            setShowScrollToBottom(false);
            return;
          }
          setShowScrollToBottom(!followIntentRef.current);
        }}
        computeItemKey={(index, entry) => getEntryKey(entry, index)}
        itemContent={renderItemContent}
      />
      <AIChatMessageDotNav
        userMessageEntries={userMessageEntries}
        messageNavEnabled={messageNavEnabled}
        isLeftSide={isLeftSide}
        activeMessageIndex={activeNavIndex}
        onJumpToUserMessage={handleJumpToUserMessage}
      />
      {showScrollToBottom ? (
        <div
          style={{ zIndex: Z.PANEL_BUTTON }}
          className="pointer-events-none absolute bottom-2.5 right-3.5">
          <button
            type="button"
            aria-label={t('底部')}
            title={t('底部')}
            onClick={handleScrollToBottom}
            className="pointer-events-auto inline-flex h-8 min-w-[40px] cursor-pointer items-center justify-center gap-1.5 rounded-full border border-line bg-overlay px-2.5 text-primary shadow-lg [transition:var(--transition)] hover:border-accent-border hover:text-accent">
            <ChevronDown size={14} />
          </button>
        </div>
      ) : null}
    </div>
  );
}

export default memo(AIChatConversation);
