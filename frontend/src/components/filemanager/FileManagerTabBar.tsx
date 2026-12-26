import React from 'react';
import { ChevronLeft, ChevronRight, Folder, Pin, Plus } from 'lucide-react';
import {
  FILE_MANAGER_SYSTEM_TAB_KIND_CWD,
  buildDirectoryItemFromPath,
  getParentPath,
  renderFileManagerTabTitle,
} from '../../utils/fileManagerHelpers.tsx';
import Tiptop from '../Tiptop.tsx';
import TabItem from '../TabItem.tsx';
import type { TabDragProps } from '../../hooks/useTabDragReorder.ts';
import type { FileManagerController } from './fileManagerController.ts';

export interface FileManagerTabBarDrag {
  draggingTabId: string;
  getTabDragProps: (tabId: string) => TabDragProps;
}

// 经典布局标签栏：溢出滚动、标签拖拽重排（与顶栏/AI/编辑器标签共用同一套指针拖拽）、
// 固定/关闭、标签右键菜单与新建标签
export function renderFileManagerTabBar(fm: FileManagerController, drag: FileManagerTabBarDrag) {
  const {
    t, isDualPaneLayout,
    fileManagerTabOverflow, fileManagerTabCanScrollLeft, fileManagerTabCanScrollRight,
    scrollFileManagerTabs, fileManagerTabScrollRef,
    handleFileManagerTabWheel, handleFileManagerTabScroll,
    fileManagerWorkspace, activeFileManagerTab, cwdSystemTabHighlight,
    activateFileManagerTab, handleCloseFileManagerTab,
    normalizePath, setContextMenu,
    showFileManagerTabIcons, hideFileManagerTabCloseButton,
    handleCreateFileManagerTab,
  } = fm;
  const { draggingTabId, getTabDragProps } = drag;
  if (isDualPaneLayout) return null;
  return (
    <div className="terminal-sub-tab-bar">
        {fileManagerTabOverflow && (
          <button
            type="button"
            className={`terminal-sub-tab-nav terminal-sub-tab-nav-left${fileManagerTabCanScrollLeft ? '' : ' disabled'}`}
            onClick={() => scrollFileManagerTabs(-1)}
            aria-label={t('向左滚动标签')}
            title={t('向左滚动标签')}
            disabled={!fileManagerTabCanScrollLeft}
          >
            <ChevronLeft size={14} />
          </button>
        )}
        <div
          ref={fileManagerTabScrollRef}
          className="terminal-sub-tab-scroll"
          onWheel={handleFileManagerTabWheel}
          onScroll={handleFileManagerTabScroll}
        >
          {fileManagerWorkspace.tabs.map((tab) => {
            const isActiveTab = activeFileManagerTab?.id === tab.id;
            const isPinnedTab = tab.pinned === true;
            const isSystemPinnedTab = tab.systemPinned === true;
            const isCwdSystemPinnedTab = String(tab.systemPinnedType || '').trim() === FILE_MANAGER_SYSTEM_TAB_KIND_CWD;
            const isCwdSystemTabHighlightVisible = isCwdSystemPinnedTab && cwdSystemTabHighlight.tabId === tab.id;
            const isDraggingTab = draggingTabId === tab.id;
            const tabDefaultTiptopText = draggingTabId
              ? null
              : (
                <>
                  <div>{tab.path || '/'}</div>
                  <div className="mt-0.5 text-xs opacity-[0.78]">{t('双击关闭标签,长按拖拽调整')}</div>
                </>
              );
            return (
              <TabItem
                key={tab.id}
                active={isActiveTab}
                dragging={isDraggingTab}
                dragProps={isSystemPinnedTab ? undefined : getTabDragProps(tab.id)}
                className={isCwdSystemPinnedTab ? 'terminal-sub-tab-cwd' : ''}
                onClick={() => { void activateFileManagerTab(tab.id); }}
                onDoubleClick={(event) => { void handleCloseFileManagerTab(tab.id, event); }}
                onContextMenu={(event) => {
                  event.preventDefault();
                  event.stopPropagation();
                  const tabPath = normalizePath(tab.path) || '/';
                  setContextMenu({
                    pos: { x: event.clientX, y: event.clientY },
                    item: buildDirectoryItemFromPath(tabPath),
                    mode: 'tab',
                    tabId: tab.id,
                    tabPath,
                    tabPinned: isPinnedTab,
                    tabSystemPinned: isSystemPinnedTab,
                    itemBasePath: getParentPath(tabPath),
                    createBasePath: tabPath,
                    showCreateActions: true,
                  });
                }}
                style={{
                  gap: isPinnedTab ? 4 : undefined,
                  paddingLeft: isPinnedTab ? 9 : undefined,
                  paddingRight: isPinnedTab ? 10 : undefined,
                }}
                close={!hideFileManagerTabCloseButton && fileManagerWorkspace.tabs.length > 1 && !isPinnedTab ? {
                  label: t('关闭'),
                  iconSize: 10,
                  onClose: (event) => { void handleCloseFileManagerTab(tab.id, event); },
                } : null}
              >
                {isCwdSystemTabHighlightVisible && (
                  <span
                    key={`cwd-system-tab-highlight-${cwdSystemTabHighlight.token}`}
                    className="terminal-sub-tab-change-ring"
                    aria-hidden="true"
                  />
                )}
                {showFileManagerTabIcons && !isSystemPinnedTab && <Folder size={11} />}
                {isPinnedTab && !isSystemPinnedTab && <Pin size={9} className="opacity-[0.78] -ml-px -mr-0.5" />}
                <Tiptop
                  text={tabDefaultTiptopText}
                  placement="bottom"
                >
                  {renderFileManagerTabTitle(tab, t)}
                </Tiptop>
              </TabItem>
            );
          })}
          <button
            type="button"
            className="tab-create-btn ml-[10px]"
            onClick={() => { void handleCreateFileManagerTab(); }}
            aria-label={t('新建标签')}
            title={t('新建标签')}
          >
            <Plus size={14} />
          </button>
        </div>
        {fileManagerTabOverflow && (
          <button
            type="button"
            className={`terminal-sub-tab-nav terminal-sub-tab-nav-right${fileManagerTabCanScrollRight ? '' : ' disabled'}`}
            onClick={() => scrollFileManagerTabs(1)}
            aria-label={t('向右滚动标签')}
            title={t('向右滚动标签')}
            disabled={!fileManagerTabCanScrollRight}
          >
            <ChevronRight size={14} />
          </button>
        )}
      </div>
  );
}
