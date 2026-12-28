import { ChevronLeft, ChevronRight, Plus } from 'lucide-react'
import Tiptop from '../Tiptop.tsx'
import TabItem from '../TabItem.tsx'
import { openGlobalContextMenu } from '../../utils/contextMenu.ts'
import { t as translate, type I18nKey } from '../../i18n.ts'
import type { AIWorkspaceTab, AIWorkspaceTabGroup } from '../../utils/aiWorkspaceTabs.ts'
import type { TabDragProps } from '../../hooks/useTabDragReorder.ts'
import type * as React from 'react'

type LooseT = (key: I18nKey, vars?: Record<string, unknown>) => string

// 工作区标签栏渲染段：溢出滚动箭头、标签项（执行中圆点/序号/标题/临时会话徽标/
// 双击关闭防误触）、右键菜单（关闭/分叉到新标签页/分叉到当前标签页/删除任务）与
// 新建按钮。从 AIPanel 外壳的 taskTabBar 原样搬移，闭包依赖经 deps 同名注入。
export interface AIWorkspaceTabBarDeps {
  t: LooseT
  sessionId: string
  terminalId: string
  tabGroup: AIWorkspaceTabGroup
  tabGroupRef: React.RefObject<AIWorkspaceTabGroup>
  tabRequestIds: Record<string, string>
  activeTabId: string
  workspaceTabNumbersOnly: boolean
  aiWorkspaceTabOverflow: boolean
  aiWorkspaceTabCanScrollLeft: boolean
  aiWorkspaceTabCanScrollRight: boolean
  // 标签条会被每个会话标签面板各渲染一份，ref 只应挂在激活标签那份上
  aiWorkspaceTabScrollRef?: React.RefObject<HTMLDivElement | null>
  aiWorkspaceTabCloseLockRef: React.RefObject<{ tabId: string; confirmed: boolean; lastInteractionAt: number } | undefined>
  suppressAIWorkspaceTabCloseInteraction: (event: React.SyntheticEvent) => void
  scrollAIWorkspaceTabs: (direction: number) => void
  handleAIWorkspaceTabScroll: () => void
  clearAIWorkspaceTabCloseUnlockTimer: () => void
  activateWorkspaceTab: (tabId: string) => void
  draggingTabId: string
  getTabDragProps: (tabId: string) => TabDragProps
  closeWorkspaceTab: (tabId: string) => void
  forkWorkspaceTabConversation: (sourceConversationId: string, sourceTabId: string, openInNewTab: boolean) => Promise<void>
  createWorkspaceTab: () => string
}

export function renderAIWorkspaceTabBar({
  t,
  sessionId,
  terminalId,
  tabGroup,
  tabGroupRef,
  tabRequestIds,
  activeTabId,
  workspaceTabNumbersOnly,
  aiWorkspaceTabOverflow,
  aiWorkspaceTabCanScrollLeft,
  aiWorkspaceTabCanScrollRight,
  aiWorkspaceTabScrollRef,
  aiWorkspaceTabCloseLockRef,
  suppressAIWorkspaceTabCloseInteraction,
  scrollAIWorkspaceTabs,
  handleAIWorkspaceTabScroll,
  clearAIWorkspaceTabCloseUnlockTimer,
  activateWorkspaceTab,
  draggingTabId,
  getTabDragProps,
  closeWorkspaceTab,
  forkWorkspaceTabConversation,
  createWorkspaceTab,
}: AIWorkspaceTabBarDeps) {
  return (
    <div
      data-ai-workspace-tab-bar="true"
      onClickCapture={suppressAIWorkspaceTabCloseInteraction}
      onDoubleClickCapture={suppressAIWorkspaceTabCloseInteraction}
      className="terminal-sub-tab-bar">
      {aiWorkspaceTabOverflow ? (
        <button
          type="button"
          className={`terminal-sub-tab-nav terminal-sub-tab-nav-left${aiWorkspaceTabCanScrollLeft ? '' : ' disabled'}`}
          onClick={() => scrollAIWorkspaceTabs(-1)}
          aria-label={t('向左滚动标签')}
          title={t('向左滚动标签')}
          disabled={!aiWorkspaceTabCanScrollLeft}>
          <ChevronLeft size={14} />
        </button>
      ) : null}
      <div
        ref={aiWorkspaceTabScrollRef}
        className="terminal-sub-tab-scroll"
        onScroll={handleAIWorkspaceTabScroll}>
        {tabGroup.tabs.map((tab: AIWorkspaceTab, index) => {
          const active = tab.id === activeTabId
          const running = Boolean(tabRequestIds[tab.id])
          const transient = tab.transient === true
          const tabTitle = tab.title || t('新对话')
          const tabLabel = workspaceTabNumbersOnly
            ? `${index + 1}`
            : `${index + 1}. ${tabTitle}${transient ? ` · ${t('临时会话')}` : ''}`
          return (
            <TabItem
              key={tab.id}
              dataAttributes={{ 'data-ai-workspace-tab-id': tab.id }}
              active={active}
              dragging={draggingTabId === tab.id}
              dragProps={getTabDragProps(tab.id)}
              onClick={() => activateWorkspaceTab(tab.id)}
              onContextMenu={(event) => {
                event.preventDefault()
                event.stopPropagation()
                const canCloseTab = tabGroupRef.current.tabs.length > 1
                const tabConversationId = typeof tab.conversationId === 'string' ? tab.conversationId.trim() : ''
                openGlobalContextMenu({
                  x: event.clientX,
                  y: event.clientY,
                  estimatedWidth: 188,
                  estimatedHeight: 120,
                  items: [
                    {
                      key: 'close-workspace-tab',
                      label: translate('关闭此选项卡'),
                      disabled: !canCloseTab,
                      onSelect: () => closeWorkspaceTab(tab.id),
                    },
                    {
                      key: 'fork-workspace-tab-conversation',
                      label: translate('分叉此选项卡任务'),
                      disabled: !tabConversationId,
                      children: [
                        {
                          key: 'fork-workspace-tab-conversation-new-tab',
                          label: translate('分叉到新标签页'),
                          disabled: !tabConversationId,
                          onSelect: () => {
                            void forkWorkspaceTabConversation(tabConversationId, tab.id, true)
                          },
                        },
                        {
                          key: 'fork-workspace-tab-conversation-current-tab',
                          label: translate('分叉到当前标签页'),
                          disabled: !tabConversationId,
                          onSelect: () => {
                            void forkWorkspaceTabConversation(tabConversationId, tab.id, false)
                          },
                        },
                      ],
                    },
                    {
                      key: 'delete-workspace-tab-conversation',
                      label: translate('删除此选项卡中任务'),
                      danger: true,
                      disabled: !tabConversationId,
                      onSelect: () => {
                        if (typeof window === 'undefined') {
                          return
                        }
                        window.dispatchEvent(new CustomEvent('ai-workspace-tab-delete-conversation', {
                          detail: { sessionId, terminalId, tabId: tab.id, conversationId: tabConversationId },
                        }))
                      },
                    },
                  ],
                })
              }}
              className={`shrink-0 basis-auto ${workspaceTabNumbersOnly ? 'ai-workspace-tab-numbers-only' : ''}`}
              style={{ maxWidth: 220 }}
              close={tabGroup.tabs.length > 1 ? {
                label: `${t('关闭')} ${tabTitle}`,
                iconSize: 10,
                onClose: () => closeWorkspaceTab(tab.id),
              } : null}>
              <Tiptop
                text={tabTitle}
                placement="bottom"
                style={{
                  display: 'flex',
                  height: '100%',
                  minWidth: 0,
                  flex: workspaceTabNumbersOnly ? '0 0 auto' : 1,
                }}>
                <button
                  type="button"
                  tabIndex={-1}
                  onClick={(event) => {
                    event.stopPropagation()
                    activateWorkspaceTab(tab.id)
                  }}
                  onDoubleClick={(event) => {
                    if (tabGroupRef.current.tabs.length <= 1 || aiWorkspaceTabCloseLockRef.current) {
                      return
                    }
                    event.preventDefault()
                    event.stopPropagation()
                    clearAIWorkspaceTabCloseUnlockTimer()
                    aiWorkspaceTabCloseLockRef.current = {
                      tabId: tab.id,
                      confirmed: false,
                      lastInteractionAt: Date.now(),
                    }
                    closeWorkspaceTab(tab.id)
                  }}
                  aria-label={tabLabel}
                  className={`min-w-0 grow basis-auto h-full flex items-center justify-start border-0 relative bg-transparent cursor-pointer text-xs tabular-nums text-inherit font-inherit ${workspaceTabNumbersOnly ? 'gap-[2px] pl-1 pr-0' : 'gap-[6px] pl-1 pr-1'}`}>
                  {running ? <span aria-label={t('执行中')} className="w-1.5 h-1.5 rounded-full bg-accent shrink-0" /> : null}
                  <span className="text-muted tabular-nums shrink-0">{index + 1}</span>
                  {workspaceTabNumbersOnly ? null : <span className="min-w-0 overflow-hidden text-ellipsis whitespace-nowrap">{tabTitle}</span>}
                  {!workspaceTabNumbersOnly && transient ? (
                    <span title={t('临时会话')} className="shrink-0 px-[5px] py-px rounded-sm bg-[rgba(var(--accent-rgb),0.12)] text-accent text-[10px] font-semibold">
                      {t('临时会话')}
                    </span>
                  ) : null}
                </button>
              </Tiptop>
            </TabItem>
          )
        })}
        <button
          type="button"
          title={t('新对话')}
          aria-label={t('新对话')}
          onClick={createWorkspaceTab}
          className="tab-create-btn ml-[10px]">
          <Plus size={14} />
        </button>
      </div>
      {aiWorkspaceTabOverflow ? (
        <button
          type="button"
          className={`terminal-sub-tab-nav terminal-sub-tab-nav-right${aiWorkspaceTabCanScrollRight ? '' : ' disabled'}`}
          onClick={() => scrollAIWorkspaceTabs(1)}
          aria-label={t('向右滚动标签')}
          title={t('向右滚动标签')}
          disabled={!aiWorkspaceTabCanScrollRight}>
          <ChevronRight size={14} />
        </button>
      ) : null}
    </div>
  )}
