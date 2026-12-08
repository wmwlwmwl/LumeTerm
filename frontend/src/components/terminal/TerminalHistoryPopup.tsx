import { useEffect, useId, useState } from 'react';
import type * as React from 'react';
import { Check, CircleAlert, Clipboard, Play, X } from 'lucide-react';
import { Z } from '../../constants/zIndex';
import { Switch } from '../ui/Switch.tsx';
import Tiptop from '../Tiptop.tsx';
import { writeClipboardText } from '../../utils/terminalHelpers.ts';
import type { I18nKey } from '../../i18n.ts';
import type { HistoryItem } from './useTerminalHistory.ts';

type LooseT = (key: I18nKey, vars?: Record<string, unknown>) => string;

interface TerminalHistoryPopupProps {
  historyPopupPos: { left: number; bottom: number }
  historyPopupRef: React.RefObject<HTMLDivElement | null>
  historyScrollRef: React.RefObject<HTMLDivElement | null>
  historySearchInputRef: React.RefObject<HTMLInputElement | null>
  altOpenHistoryEnabled: boolean
  setAltOpenHistoryEnabled: React.Dispatch<React.SetStateAction<boolean>>
  historyMode: 'server' | 'global'
  setHistoryMode: React.Dispatch<React.SetStateAction<'server' | 'global'>>
  historyStatus: 'loading' | 'ready' | 'error'
  canEditHistory: boolean
  closeHistory: () => void
  displayHistory: HistoryItem[]
  searchQuery: string
  setSearchQuery: (query: string) => void
  historySelectedIndex: number
  handleHistorySearchKeyDown: (event: React.KeyboardEvent<HTMLInputElement>) => void
  selectHistoryCmd: (cmd: string) => void
  executeCommand: (directCmd?: string) => void
  clearHistory: () => Promise<void>
  deleteHistoryItem: (id: HistoryItem['id']) => Promise<void>
  t: LooseT
}

export function TerminalHistoryPopup({
  historyPopupPos,
  historyPopupRef,
  historyScrollRef,
  historySearchInputRef,
  altOpenHistoryEnabled,
  setAltOpenHistoryEnabled,
  historyMode,
  setHistoryMode,
  historyStatus,
  canEditHistory,
  closeHistory,
  displayHistory,
  searchQuery,
  setSearchQuery,
  historySelectedIndex,
  handleHistorySearchKeyDown,
  selectHistoryCmd,
  executeCommand,
  clearHistory,
  deleteHistoryItem,
  t,
}: TerminalHistoryPopupProps) {
  const listId = useId();
  const [copyFeedback, setCopyFeedback] = useState<{ id: HistoryItem['id']; success: boolean } | null>(null);
  const copyFeedbackText = copyFeedback && t(copyFeedback.success ? '已复制' : '复制失败');

  useEffect(() => {
    if (!copyFeedback) return;
    const timer = window.setTimeout(() => setCopyFeedback(null), 2000);
    return () => window.clearTimeout(timer);
  }, [copyFeedback]);

  const copyHistoryItem = async (item: HistoryItem) => {
    try {
      await writeClipboardText(item.command);
      setCopyFeedback({ id: item.id, success: true });
    } catch {
      setCopyFeedback({ id: item.id, success: false });
    }
  };

  return (
    <div
      ref={historyPopupRef}
      role="dialog"
      aria-label={t('历史命令')}
      onKeyDown={event => {
        if (event.key !== 'Escape' || event.nativeEvent.isComposing) return;
        event.preventDefault();
        event.stopPropagation();
        closeHistory();
      }}
      className="term-popup flex flex-col box-border w-[480px] max-w-[calc(100%-16px)] overflow-y-auto text-sm"
      style={{
        position: 'absolute',
        left: historyPopupPos.left,
        bottom: historyPopupPos.bottom,
        maxHeight: `calc(100% - ${historyPopupPos.bottom + 8}px)`,
        zIndex: Z.POPUP,
        fontFamily: 'var(--font-terminal)',
      }}
    >
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--term-separator)] px-3 py-1.5">
        <span className="text-[var(--term-status-color)] text-xs font-semibold">{t('历史命令')}</span>
        <div className="ml-auto flex flex-wrap items-center justify-end gap-2 text-xs text-secondary">
          <div className="flex items-center gap-1.5">
            <Switch size="sm" checked={altOpenHistoryEnabled} aria-label={t('Alt 打开历史指令')} onChange={() => {
              const enabled = !altOpenHistoryEnabled;
              setAltOpenHistoryEnabled(enabled);
              localStorage.setItem('altOpenHistory', String(enabled));
              window.dispatchEvent(new CustomEvent('alt-open-history-changed', { detail: enabled }));
            }} />
            <span>{t('Alt 打开历史指令')}</span>
          </div>
          <button
            type="button"
            onClick={clearHistory}
            disabled={!canEditHistory}
            className="shrink-0 rounded-[var(--radius-sm)] border border-line bg-raised px-2 py-1 enabled:cursor-pointer enabled:hover:bg-hover enabled:hover:text-danger focus-visible:text-danger disabled:opacity-40"
          >
            {t('清空列表')}
          </button>
          <button
            type="button"
            onClick={closeHistory}
            aria-label={t('关闭')}
            className="inline-flex h-[26px] w-[26px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] border border-line bg-raised text-secondary cursor-pointer transition-colors duration-[80ms] hover:bg-hover hover:text-danger"
          >
            <X size={14} />
          </button>
        </div>
      </div>

      <span role="status" className="sr-only">{copyFeedbackText}</span>
      <div ref={historyScrollRef} className="flex-1 min-h-0 overflow-y-auto overscroll-contain">
        {displayHistory.length === 0 ? (
          <div role="status" className="p-5 text-center text-[var(--term-muted)] text-sm">
            {t(historyStatus === 'loading' ? '加载中...' : historyStatus === 'error' ? '加载失败'
              : searchQuery ? '无匹配结果' : '暂无历史记录')}
          </div>
        ) : (
          <div id={listId} role="grid" aria-label={t('历史命令')}>
            {displayHistory.map((item, index) => {
              const isSelected = historySelectedIndex === index;
              const itemCopyFeedback = copyFeedback?.id === item.id ? copyFeedback : null;
              const CopyIcon = itemCopyFeedback ? (itemCopyFeedback.success ? Check : CircleAlert) : Clipboard;
              return (
                <div
                  key={item.id}
                  id={`${listId}-${index}`}
                  data-history-index={index}
                  role="row"
                  aria-selected={isSelected}
                  className={`flex items-center justify-between pr-2.5 border-b border-[var(--term-separator)] transition-colors duration-[80ms] ${
                    isSelected ? 'bg-accent-dim text-accent' : 'hover:bg-hover text-[var(--term-input-color)]'
                  }`}
                >
                  <div role="gridcell" className="flex-1 min-w-0">
                    <button
                      type="button"
                      onClick={() => selectHistoryCmd(item.command)}
                      className="block w-full min-h-9 truncate pl-2.5 pr-2 text-left cursor-pointer"
                      title={item.command}
                    >
                      {item.command}
                    </button>
                  </div>
                  <div role="gridcell" className="flex items-center gap-[3px] shrink-0">
                    <Tiptop text={t('执行')}>
                      <button
                        type="button"
                        onClick={() => executeCommand(item.command)}
                        aria-label={t('执行')}
                        className="inline-flex items-center justify-center w-6 h-6 border border-line bg-raised rounded-[var(--radius-sm)] text-secondary cursor-pointer transition-colors duration-[80ms] hover:text-primary"
                      >
                        <Play size={12} />
                      </button>
                    </Tiptop>
                    <Tiptop text={itemCopyFeedback ? copyFeedbackText : t('复制')} forceVisible={itemCopyFeedback !== null}>
                      <button
                        type="button"
                        onClick={() => void copyHistoryItem(item)}
                        aria-label={t('复制')}
                        className={`inline-flex items-center justify-center w-6 h-6 border border-line bg-raised rounded-[var(--radius-sm)] cursor-pointer transition-colors duration-[80ms] ${
                          itemCopyFeedback ? (itemCopyFeedback.success ? 'text-success' : 'text-danger') : 'text-secondary hover:text-primary'
                        }`}
                      >
                        <CopyIcon size={12} />
                      </button>
                    </Tiptop>
                    <Tiptop text={t('删除')}>
                      <button
                        type="button"
                        onClick={() => void deleteHistoryItem(item.id)}
                        disabled={!canEditHistory}
                        aria-label={t('删除')}
                        className="inline-flex items-center justify-center w-6 h-6 border border-line bg-raised rounded-[var(--radius-sm)] text-secondary cursor-pointer transition-colors duration-[80ms] enabled:hover:bg-danger-dim enabled:hover:text-danger focus-visible:text-danger disabled:opacity-40"
                      >
                        <X size={12} />
                      </button>
                    </Tiptop>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      <div className="flex shrink-0 flex-wrap items-center gap-2 px-3 py-2 border-t border-[var(--term-separator)]">
        <input
          ref={historySearchInputRef}
          type="search"
          name="terminal-history-search"
          autoComplete="off"
          role="combobox"
          aria-label={t('搜索命令历史')}
          aria-autocomplete="list"
          aria-haspopup="grid"
          aria-expanded={displayHistory.length > 0}
          aria-controls={displayHistory.length > 0 ? listId : undefined}
          aria-activedescendant={historySelectedIndex >= 0 ? `${listId}-${historySelectedIndex}` : undefined}
          value={searchQuery}
          onChange={e => setSearchQuery(e.target.value)}
          onKeyDown={handleHistorySearchKeyDown}
          placeholder={t('搜索命令...')}
          className="flex-1 min-w-24 h-8.5 px-2.5 bg-sunken border border-line rounded-[var(--radius-sm)] text-xs text-primary outline-none focus:border-focus focus:ring-1 focus:ring-accent/30"
        />
        <div className="inline-flex h-8.5 items-center gap-0.5 rounded-[var(--radius-sm)] border border-line-subtle bg-sunken p-0.5 shrink-0">
          {(['server', 'global'] as const).map(mode => (
            <button
              key={mode}
              type="button"
              className={`h-7 px-3 rounded-[6px] text-xs transition-colors cursor-pointer ${
                historyMode === mode
                  ? 'bg-accent text-white font-semibold shadow-xs'
                  : 'text-secondary hover:text-primary hover:bg-hover/60'
              }`}
              onClick={() => setHistoryMode(mode)}
              aria-pressed={historyMode === mode}
            >
              {t(mode === 'server' ? '当前服务器' : '全部服务器')}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}
