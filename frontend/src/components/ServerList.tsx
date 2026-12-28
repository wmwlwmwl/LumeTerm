import { Monitor, SearchX } from 'lucide-react';
import { useTranslation } from '../i18n.ts';
import { Button, EmptyState } from './ui';
import { ServerCardItem } from './serverList/ServerCardItem.tsx';
import { ServerContextMenu } from './serverList/ServerContextMenu.tsx';
import { ServerGroupHeader } from './serverList/ServerGroupHeader.tsx';
import type { ServerListProps } from './serverList/serverListTypes.ts';
import { ServerTableItem } from './serverList/ServerTableItem.tsx';
import { useServerList } from './serverList/useServerList.ts';

export default function ServerList(props: ServerListProps) {
  const {
    servers,
    pingEnabled,
    pings,
    viewMode = 'grid',
    hideSensitive = false,
    searchQuery = '',
    onClearSearch,
    onAddFirstServer,
    onConnect,
    onClone,
    onDelete,
    onMoveGroup,
    selectionMode = false,
    onSelectChange,
    onGroupDelete,
  } = props;

  const { t } = useTranslation();

  const {
    menuServer,
    menuPos,
    groupHeaderMenu,
    setGroupHeaderMenu,
    groupMenu,
    setGroupMenu,
    menuSourceRef,
    submenuToggleRef,
    closeServerMenu,
    tryConnect,
    connectedSessionMap,
    mask,
    getEditAnimationPayload,
    triggerEdit,
    handleContextMenu,
    connectedServerIds,
    activeServerId,
    selectedSet,
    allGroupServerIds,
    handleServerClick,
    handleShiftClick,
    handleGroupToggleSelect,
    isGroupSelected,
    isGroupPartiallySelected,
    existingGroups,
    toggleGroup,
    openGroupHeaderMenu,
    handleRenameGroupFromMenu,
    moveGroup,
    serverDragProps,
    getGroupDragProps,
    groupDropLine,
    flatItems,
  } = useServerList(props);

  if (servers.length === 0) {
    if (searchQuery.trim()) {
      return (
        <EmptyState
          className="mt-5"
          icon={<SearchX size={48} strokeWidth={1.5} />}
          text={t('无匹配结果')}
          action={onClearSearch && (
            <Button variant="secondary" size="sm" onClick={onClearSearch}>
              {t('清除搜索')}
            </Button>
          )}
        />
      );
    }
    return (
      <EmptyState
        className="mt-5"
        icon={<Monitor size={48} strokeWidth={1.5} />}
        text={t('暂无服务器')}
        action={onAddFirstServer && (
          <Button variant="primary" size="sm" onClick={onAddFirstServer}>
            {t('添加')}
          </Button>
        )}
      />
    );
  }

  const commonItemProps = {
    selectedSet,
    selectionMode,
    handleShiftClick,
    handleServerClick,
    tryConnect,
    handleContextMenu,
    onSelectChange,
    hideSensitive,
    mask,
    triggerEdit,
    saveFlowHighlights: props.saveFlowHighlights,
  };

  const groupHeaderProps = {
    selectionMode,
    isGroupSelected,
    isGroupPartiallySelected,
    handleGroupToggleSelect,
    toggleGroup,
    openGroupHeaderMenu,
    onGroupDelete,
    allGroupServerIds,
    moveGroup,
  };

  return (
    <>
      {viewMode === 'grid' ? (
        <div className="server-grid">
            {flatItems.map((item, idx) =>
              item.type === 'header' ? (
                <ServerGroupHeader
                  key={`__group_${item.groupName || 'ungrouped'}`}
                  groupName={item.groupName}
                  count={item.count}
                  collapsed={item.collapsed}
                  dragProps={getGroupDragProps(item.groupName)}
                  {...groupHeaderProps}
                />
              ) : (
                <ServerCardItem
                  key={item.server.id}
                  server={item.server}
                  flatIdx={idx}
                  ping={pingEnabled ? pings[item.server.id] : undefined}
                  active={activeServerId === item.server.id}
                  connected={connectedServerIds.has(item.server.id)}
                  sessionOsInfo={connectedSessionMap.get(item.server.id)?.osInfo}
                  dragProps={serverDragProps.get(item.server.id)}
                  {...commonItemProps}
                />
              ),
            )}
          </div>
        ) : (
          <div className="server-table-container">
            <table className="server-table">
              <thead>
                <tr>
                  {selectionMode && <th className="w-9"></th>}
                  <th>{t('系统')}</th>
                  <th>{t('别名')}</th>
                  <th>{t('主机地址')}</th>
                  <th>{t('用户名')}</th>
                  <th>{t('状态')}</th>
                  <th>{t('操作')}</th>
                </tr>
              </thead>
              <tbody>
                {flatItems.map((item, idx) =>
                  item.type === 'header' ? (
                    <ServerGroupHeader
                      key={`__group_${item.groupName || 'ungrouped'}`}
                      groupName={item.groupName}
                      count={item.count}
                      collapsed={item.collapsed}
                      isTableView
                      dragProps={getGroupDragProps(item.groupName)}
                      {...groupHeaderProps}
                    />
                  ) : (
                    <ServerTableItem
                      key={item.server.id}
                      server={item.server}
                      flatIdx={idx}
                      ping={pingEnabled ? pings[item.server.id] : undefined}
                      active={activeServerId === item.server.id}
                      connected={connectedServerIds.has(item.server.id)}
                      sessionOsInfo={connectedSessionMap.get(item.server.id)?.osInfo}
                      dragProps={serverDragProps.get(item.server.id)}
                      {...commonItemProps}
                    />
                  ),
                )}
              </tbody>
            </table>
          </div>
        )}

      {groupDropLine && (
        <div
          className="group-drop-indicator"
          style={{ top: groupDropLine.top, left: groupDropLine.left, width: groupDropLine.width }}
        />
      )}

      <ServerContextMenu
        groupHeaderMenu={groupHeaderMenu}
        setGroupHeaderMenu={setGroupHeaderMenu}
        handleRenameGroupFromMenu={handleRenameGroupFromMenu}
        menuServer={menuServer}
        credentials={props.credentials}
        menuPos={menuPos}
        closeServerMenu={closeServerMenu}
        onConnect={onConnect}
        triggerEdit={triggerEdit}
        menuSourceRef={menuSourceRef}
        onClone={onClone}
        getEditAnimationPayload={getEditAnimationPayload}
        onMoveGroup={onMoveGroup}
        submenuToggleRef={submenuToggleRef}
        setGroupMenu={setGroupMenu}
        onDelete={onDelete}
        groupMenu={groupMenu}
        existingGroups={existingGroups}
        addToast={props.addToast}
      />
    </>
  );
}
