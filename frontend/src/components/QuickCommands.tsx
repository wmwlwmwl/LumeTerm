import { forwardRef, useLayoutEffect, useMemo, useRef, useState, type DragEvent, type Ref } from 'react';
import { createPortal } from 'react-dom';
import { ChevronLeft, Folder, FolderPlus, List, Pencil, Rocket, SquarePen, Trash2, X } from 'lucide-react';
import { Z } from '../constants/zIndex.ts';
import { Button, ContextMenu, Modal, type MenuItem } from './ui';
import { QuickCommandDetail } from './quickCommands/QuickCommandDetail.tsx';
import { QuickCommandDialog } from './quickCommands/QuickCommandDialog.tsx';
import { QuickCommandEditor } from './quickCommands/QuickCommandEditor.tsx';
import { TreeNode } from './quickCommands/QuickCommandTreeNode.tsx';
import {
  filterTree,
  inputClass,
  resolvePath,
  type QuickCommandDropTarget,
  type QuickCommandsHandle,
  type QuickCommandsProps,
  type QuickCommandTreeEntry,
} from './quickCommands/quickCommandTypes.ts';
import { useQuickCommands } from './quickCommands/useQuickCommands.ts';
import Tiptop from './Tiptop.tsx';

export type { QuickCommandsHandle };

function rowDropPosition(e: DragEvent<HTMLElement>, allowInside: boolean): QuickCommandDropTarget['position'] {
  const { left, width } = e.currentTarget.getBoundingClientRect();
  const x = (e.clientX - left) / width;
  if (allowInside && x >= 0.25 && x <= 0.75) return 'inside';
  return x < 0.5 ? 'before' : 'after';
}

function flattenCommands(entries: QuickCommandTreeEntry[]): QuickCommandTreeEntry[] {
  return entries.flatMap((entry) => entry.item.type === 'group' ? flattenCommands(entry.children) : [entry]);
}

const QuickCommands = forwardRef<QuickCommandsHandle, QuickCommandsProps>(function QuickCommands(
  props: QuickCommandsProps,
  ref: Ref<QuickCommandsHandle>,
) {
  const { connectedSessions = [], onClose } = props;
  const [view, setView] = useState(() => localStorage.getItem('quickCommandsView') === 'row' ? 'row' : 'tree');
  const [rowGroupPath, setRowGroupPath] = useState<string | null>(null);
  const [rowFocus, setRowFocus] = useState<{ path: string; from: HTMLButtonElement } | null>(null);
  const rowRootList = useRef<HTMLDivElement>(null);
  const rowGroupList = useRef<HTMLDivElement>(null);
  const horizontal = view === 'row';

  const {
    t,
    commands,
    selectedPath,
    setSelectedPath,
    selectedItem,
    contextMenu,
    sendTarget,
    setSendTarget,
    showCmdBar,
    setShowCmdBar,
    showCmdEditor,
    setShowCmdEditor,
    cmdEditorText,
    setCmdEditorText,
    cmdEditorAddCR,
    setCmdEditorAddCR,
    cmdEditorClearAfterSend,
    setCmdEditorClearAfterSend,
    cmdEditorShowOpts,
    setCmdEditorShowOpts,
    dialog,
    setDialog,
    dlgName,
    setDlgName,
    dlgCmd,
    setDlgCmd,
    dlgAddCR,
    setDlgAddCR,
    paramHistory,
    setParamHistory,
    paramValues,
    setParamValues,
    historyDropdown,
    setHistoryDropdown,
    historySearch,
    setHistorySearch,
    searchText,
    setSearchText,
    canReorder,
    dropTarget,
    dirty,
    confirmUnsaved,
    setConfirmUnsaved,
    editGroupName,
    setEditGroupName,
    clearDrag,
    dragItemProps,
    dropProps,
    moveItem,
    handleMove,
    handleSelect,
    handleConfirmSave,
    handleConfirmDiscard,
    handleContextMenu,
    closeContextMenu,
    doExecute,
    doContextAction,
    openAddCmdDialog,
    openEditCmdDialog,
    renameGroup,
    handleDlgSave,
    sendEditorCommand,
    save,
  } = useQuickCommands(props, ref);
  const displayed = useMemo(() => {
    const entries = filterTree(commands, searchText);
    return horizontal && searchText ? flattenCommands(entries) : entries;
  }, [commands, searchText, horizontal]);
  const rowGroup = horizontal && rowGroupPath ? resolvePath(commands, rowGroupPath).item : null;
  const groupContents = useMemo(() => {
    if (rowGroup?.type !== 'group' || !rowGroupPath) return [];
    const entries = filterTree(rowGroup.children || [], searchText, rowGroupPath);
    return searchText ? flattenCommands(entries) : entries;
  }, [rowGroup, rowGroupPath, searchText]);

  useLayoutEffect(() => {
    if (!rowFocus) return;
    setRowFocus(null);
    const { path, from } = rowFocus;
    const active = document.activeElement;
    if (active !== from && (from.isConnected || active !== document.body)) return;
    const list = path.includes('/') ? rowGroupList.current : rowRootList.current;
    list?.querySelector<HTMLButtonElement>(`[data-command-path="${path}"]`)?.focus();
  }, [rowFocus]);

  const openRowGroup = (path: string | null) => {
    setRowGroupPath(path);
    closeContextMenu();
    setHistoryDropdown(null);
  };

  const deleteContextItem = async () => {
    const remapPath = await doContextAction('delete');
    if (remapPath) setRowGroupPath((path) => path && remapPath(path));
  };

  const moveRowItem = async (sourcePath: string, target: QuickCommandDropTarget) => {
    const move = await moveItem(sourcePath, target);
    if (!move) return null;
    if (target.position === 'inside' && target.path !== null) openRowGroup(move.remapPath(target.path));
    else setRowGroupPath((path) => path && move.remapPath(path));
    return move;
  };

  const renderRowItem = ({ item, path }: QuickCommandTreeEntry, inGroup = false) => {
    const isGroup = item.type === 'group';
    const label = item.name || (isGroup ? t('文件夹') : t('未命名命令'));
    const canMoveInto = !inGroup && !isGroup && rowGroup?.type === 'group';
    const dropPosition = dropTarget?.path === path ? dropTarget.position
      : dropTarget?.path === null && !inGroup && path === String(commands.length - 1) ? 'after' : null;
    const dropSide = dropPosition === 'before' ? 'left-0' : dropPosition === 'after' ? 'right-0' : '';
    return (
      <Button
        key={path}
        variant="secondary"
        size="sm"
        className={`relative max-w-[min(12rem,100%)] shrink-0 ${inGroup ? 'px-1.5' : ''} ${canReorder ? 'cursor-grab active:cursor-grabbing' : ''} ${dropPosition === 'inside' ? 'bg-active outline outline-1 outline-dashed outline-accent -outline-offset-1' : ''}`}
        aria-pressed={isGroup ? rowGroupPath === path || Boolean(rowGroupPath?.startsWith(`${path}/`)) : selectedPath === path}
        aria-haspopup="menu"
        aria-keyshortcuts={canReorder ? `Alt+ArrowLeft Alt+ArrowRight${inGroup ? ' Alt+ArrowUp' : canMoveInto ? ' Alt+ArrowDown' : ''}` : undefined}
        data-command-path={path}
        title={label}
        {...dragItemProps(path)}
        {...dropProps((e, sourcePath) => {
          const source = resolvePath(commands, sourcePath).item;
          const allowInside = isGroup && source?.type !== 'group' && sourcePath.replace(/\/\d+$/, '') !== path;
          return { path, position: rowDropPosition(e, allowInside) };
        }, moveRowItem)}
        onKeyDown={canReorder ? async (e) => {
          if (!e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
          const inside = e.key === 'ArrowDown' && canMoveInto;
          const outside = e.key === 'ArrowUp' && inGroup;
          const left = e.key === 'ArrowLeft';
          if (!inside && !outside && !left && e.key !== 'ArrowRight') return;
          e.preventDefault();
          e.stopPropagation();
          const button = e.currentTarget;
          const sibling = left ? button.previousElementSibling : button.nextElementSibling;
          const targetPath = inside ? rowGroupPath : outside ? path.split('/')[0] : sibling?.getAttribute('data-command-path');
          if (!targetPath) return;
          const move = await moveRowItem(path, { path: targetPath, position: inside ? 'inside' : left ? 'before' : 'after' });
          if (move) setRowFocus({ path: move.movedPath, from: button });
        } : undefined}
        onClick={() => {
          if (isGroup) openRowGroup(path);
          else handleSelect(path);
        }}
        onDoubleClick={!isGroup ? (e) => {
          e.stopPropagation();
          if (selectedPath === path) doExecute(item);
        } : undefined}
        onContextMenu={(e) => {
          e.preventDefault();
          e.stopPropagation();
          handleContextMenu(e, path, isGroup ? 'group' : 'command');
        }}
      >
        {dropSide && <span aria-hidden="true" className={`pointer-events-none absolute inset-y-0.5 w-0.5 rounded-full bg-success ${dropSide}`} />}
        {isGroup && <Folder size={13} className="shrink-0" />}
        <span className="truncate">{label}</span>
      </Button>
    );
  };

  const searchInput = (
    <input
      type="text"
      name="qc-search"
      aria-label={t('搜索命令...')}
      autoComplete="off"
      value={searchText}
      onChange={(e) => setSearchText(e.target.value)}
      placeholder={t('搜索命令...')}
      className={inputClass}
    />
  );

  return (
    <div
      onMouseDown={(e) => e.stopPropagation()}
      className="flex flex-col h-full bg-overlay overflow-hidden font-sans"
    >
      {/* ── 工具栏 ── */}
      <div className="flex flex-wrap items-center gap-1.5 px-2.5 py-1.5 border-b border-line-subtle shrink-0">
        <Button
          variant="primary"
          size="sm"
          onClick={() => {
            closeContextMenu();
            openAddCmdDialog(horizontal ? rowGroupPath : selectedPath);
          }}
        >
          {t('＋ 添加命令')}
        </Button>
        <Button
          variant="secondary"
          size="sm"
          onClick={() => {
            closeContextMenu();
            setDialog({ type: 'addGroup', contextPath: '', sourceList: commands });
            setDlgName(''); setDlgCmd(''); setDlgAddCR(true);
          }}
        >
          <FolderPlus size={14} /> {t('添加分组')}
        </Button>
        <Button
          variant="secondary"
          size="sm"
          aria-pressed={showCmdEditor}
          onMouseDown={(e) => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation();
            closeContextMenu();
            setCmdEditorShowOpts(false);
            setShowCmdEditor((v) => !v);
          }}
        >
          {t('命令编辑器')}
        </Button>
        <Tiptop text={showCmdBar ? t('取消在终端固定显示命令') : t('在终端固定显示命令, 点击后确认发送')}>
          <Button
            variant="secondary"
            size="sm"
            aria-pressed={showCmdBar}
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              closeContextMenu();
              const next = !showCmdBar;
              setShowCmdBar(next);
              localStorage.setItem('terminalQuickCmdBar', String(next));
              window.dispatchEvent(new CustomEvent('quick-cmd-bar-changed', { detail: next }));
            }}
          >
            <List size={14} /> {t('固定到终端')}
          </Button>
        </Tiptop>
        <div className="flex-1" />
        {!showCmdEditor && (
          <div role="group" aria-label={t('快捷命令')} className="flex items-center gap-0.5">
            {([['tree', t('树形')], ['row', t('横排')]] as const).map(([mode, label]) => (
              <Button
                key={mode}
                variant={view === mode ? 'ghost' : 'secondary'}
                size="sm"
                aria-pressed={view === mode}
                onClick={() => {
                  closeContextMenu();
                  setHistoryDropdown(null);
                  clearDrag();
                  if (mode === 'tree') setRowGroupPath(null);
                  setView(mode);
                  localStorage.setItem('quickCommandsView', mode);
                }}
              >
                {label}
              </Button>
            ))}
          </div>
        )}
        {onClose && (
          <Button
            variant="secondary"
            size="sm"
            className="px-1.5"
            onClick={() => {
              if (dirty) {
                setConfirmUnsaved({ close: true });
                return;
              }
              onClose();
            }}
            aria-label={t('关闭')}
          >
            <X size={14} />
          </Button>
        )}
      </div>

      <div className={`flex-1 min-h-0 overflow-hidden ${horizontal && !showCmdEditor
        ? '@container grid grid-cols-[min(36%,220px)_minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)]'
        : 'flex'
      }`}>
        {showCmdEditor ? (
          <QuickCommandEditor
            cmdEditorText={cmdEditorText}
            setCmdEditorText={setCmdEditorText}
            cmdEditorAddCR={cmdEditorAddCR}
            setCmdEditorAddCR={setCmdEditorAddCR}
            cmdEditorClearAfterSend={cmdEditorClearAfterSend}
            setCmdEditorClearAfterSend={setCmdEditorClearAfterSend}
            cmdEditorShowOpts={cmdEditorShowOpts}
            setCmdEditorShowOpts={setCmdEditorShowOpts}
            setShowCmdEditor={setShowCmdEditor}
            sendEditorCommand={sendEditorCommand}
            sendTarget={sendTarget}
            setSendTarget={setSendTarget}
            connectedSessions={connectedSessions}
          />
        ) : (
          <>
            {horizontal && (
              <div className="col-span-2 flex min-w-0 items-center gap-1 border-b border-line-subtle bg-sunken px-1.5 py-1">
                <div className="w-[calc(min(28cqw,9rem)_-_0.75rem_-_1px)] shrink-0 px-0.5">{searchInput}</div>
                <div
                  ref={rowRootList}
                  role="group"
                  aria-label={t('快捷命令列表')}
                  className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto p-0.5"
                  {...dropProps((e, sourcePath) => {
                    const last = e.currentTarget.lastElementChild;
                    if (!sourcePath.includes('/') || e.target !== e.currentTarget || !last ||
                      e.clientX < last.getBoundingClientRect().right) return null;
                    return { path: null, position: 'after' };
                  }, moveRowItem)}
                >
                  {displayed.length > 0 ? displayed.map((entry) => renderRowItem(entry)) : (
                    <div className="text-xs text-muted">
                      {searchText ? t('无匹配结果') : t('点击上方按钮添加命令')}
                    </div>
                  )}
                </div>
              </div>
            )}
            <div
              onClick={horizontal ? undefined : (e) => { if (e.target === e.currentTarget) { setSelectedPath(null); closeContextMenu(); } }}
              className={`flex shrink-0 flex-col border-r border-line-subtle px-1.5 py-1 ${horizontal
                ? 'min-w-0 bg-sunken'
                : `w-[220px] overflow-y-auto transition-colors duration-[80ms] ${
                  dropTarget?.path === null ? 'bg-active outline outline-1 outline-dashed outline-accent' : 'bg-sunken'
                }`
              }`}
            >
              {!horizontal && <div className="shrink-0 px-0.5 pt-0.5 pb-1.5">{searchInput}</div>}
              {horizontal ? (
                rowGroupPath && rowGroup?.type === 'group' && (
                  <div key={rowGroupPath} ref={rowGroupList} role="group" aria-label={rowGroup.name || t('文件夹')} className="flex min-h-0 flex-1 flex-wrap content-start items-center gap-1 overflow-y-auto p-0.5">
                    <Button
                      variant="ghost"
                      size="sm"
                      className="w-full min-w-0 shrink-0 justify-start text-muted"
                      aria-label={`${t('返回上级')}：${rowGroup.name || t('文件夹')}`}
                      title={t('返回上级')}
                      onClick={() => openRowGroup(rowGroupPath.split('/').slice(0, -1).join('/') || null)}
                    >
                      <ChevronLeft size={13} className="shrink-0" />
                      <span className="truncate">{rowGroup.name || t('文件夹')}</span>
                    </Button>
                    {groupContents.length > 0 ? groupContents.map((entry) => renderRowItem(entry, true)) : (
                      <div className="text-xs text-muted">
                        {searchText ? t('无匹配结果') : t('点击上方按钮添加命令')}
                      </div>
                    )}
                  </div>
                )
              ) : (
                <div
                  className="flex-1 overflow-y-auto"
                  {...dropProps((e) => e.target === e.currentTarget ? { path: null, position: 'after' } : null)}
                >
                  {displayed.length === 0 ? (
                    <div className="p-4 text-center text-muted text-sm">
                      {searchText ? t('无匹配结果') : t('点击上方按钮添加命令')}
                    </div>
                  ) : displayed.map((entry) => (
                    <TreeNode
                      key={entry.path}
                      entry={entry}
                      searching={Boolean(searchText)}
                      selectedPath={selectedPath}
                      onSelect={handleSelect}
                      onExecute={doExecute}
                      onContextMenu={handleContextMenu}
                      onMove={handleMove}
                      canReorder={canReorder}
                      dragItemProps={dragItemProps}
                      dropProps={dropProps}
                      dropTarget={dropTarget}
                    />
                  ))}
                </div>
              )}
            </div>

            <div className={`flex-1 flex flex-col min-w-0 min-h-0 ${horizontal ? 'overflow-y-auto' : 'overflow-hidden'}`}>
              <div className={`flex-1 flex flex-col overflow-hidden ${horizontal ? 'min-h-28' : 'min-h-0'}`}>
                <QuickCommandDetail
                  key={selectedPath}
                  selectedItem={horizontal && selectedItem?.type === 'group' ? null : selectedItem}
                  editGroupName={editGroupName}
                  setEditGroupName={setEditGroupName}
                  saveGroupName={() => { if (selectedPath) void renameGroup(selectedPath, editGroupName); }}
                  openAddCmdToGroup={() => openAddCmdDialog(selectedPath)}
                  openEditCmdDialog={() => { if (selectedPath) openEditCmdDialog(selectedPath); }}
                  paramValues={paramValues}
                  setParamValues={setParamValues}
                  paramHistory={paramHistory}
                  setParamHistory={setParamHistory}
                  historyDropdown={historyDropdown}
                  setHistoryDropdown={setHistoryDropdown}
                  historySearch={historySearch}
                  setHistorySearch={setHistorySearch}
                  doExecute={doExecute}
                  sendTarget={sendTarget}
                  setSendTarget={setSendTarget}
                  connectedSessions={connectedSessions}
                  toggleAddCR={(checked) => {
                    const list = structuredClone(commands);
                    const r = resolvePath(list, selectedPath || '');
                    r.parent[r.idx].addCR = checked;
                    save(list);
                  }}
                />
              </div>
            </div>
          </>
        )}
      </div>

      {/* ── 右键上下文菜单 ── */}
      {contextMenu && createPortal(
        <ContextMenu
          x={contextMenu.x}
          y={contextMenu.y}
          minWidth={160}
          onClose={closeContextMenu}
          items={contextMenu.type === 'group' ? ([
            { label: t('＋ 添加命令'), onSelect: () => doContextAction('addCmd') },
            { label: t('添加子分组'), icon: <FolderPlus size={14} />, onSelect: () => doContextAction('addGroup') },
            'separator',
            { label: t('重命名分组'), icon: <Pencil size={14} />, onSelect: () => doContextAction('editGroup') },
            'separator',
            { label: t('删除分组'), icon: <Trash2 size={14} />, danger: true, onSelect: deleteContextItem },
          ] as MenuItem[]) : ([
            { label: t('执行'), icon: <Rocket size={14} />, onSelect: () => doContextAction('execute') },
            { label: t('编辑'), icon: <SquarePen size={14} />, onSelect: () => doContextAction('edit') },
            'separator',
            { label: t('删除'), icon: <Trash2 size={14} />, danger: true, onSelect: deleteContextItem },
          ] as MenuItem[])}
        />,
        document.body,
      )}

      {/* ── 未保存修改确认对话框 ── */}
      {confirmUnsaved && (
        <Modal
          open
          size="sm"
          zIndex={Z.DIALOG}
          onClose={() => setConfirmUnsaved(null)}
          title={t('未保存的修改')}
        >
          <div className="text-sm text-secondary">
            {t('当前命令有未保存的修改，是否保存？')}
          </div>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" size="sm" onClick={() => setConfirmUnsaved(null)}>{t('取消')}</Button>
            <Button variant="danger" size="sm" onClick={handleConfirmDiscard}>{t('不保存')}</Button>
            <Button variant="primary" size="sm" onClick={handleConfirmSave}>{t('保存')}</Button>
          </div>
        </Modal>
      )}

      {/* ── 添加/编辑对话框 ── */}
      <QuickCommandDialog
        dialog={dialog}
        setDialog={setDialog}
        dlgName={dlgName}
        setDlgName={setDlgName}
        dlgCmd={dlgCmd}
        setDlgCmd={setDlgCmd}
        dlgAddCR={dlgAddCR}
        setDlgAddCR={setDlgAddCR}
        handleDlgSave={async () => {
          const remapPath = await handleDlgSave();
          if (remapPath) setRowGroupPath((path) => path && remapPath(path));
        }}
      />
    </div>
  );
});

export default QuickCommands;
