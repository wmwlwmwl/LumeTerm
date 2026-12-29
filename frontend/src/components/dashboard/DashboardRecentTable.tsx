import { Clock, X } from 'lucide-react';
import { memo } from 'react';
import type * as config from '../../../bindings/lumeterm/internal/config/models';
import { useTranslation } from '../../i18n.ts';
import { Button, EmptyState } from '../ui';
import { maskSensitiveText, type DashboardSessionLike } from './dashboardTypes.ts';

export interface DashboardRecentTableProps {
  recentServers: config.Connection[];
  filteredRecentServers: config.Connection[];
  sessions: DashboardSessionLike[];
  activeSessionId: string | null;
  hideSensitive: boolean;
  onConnect?: (server: config.Connection) => void;
  onRemoveRecentConnection?: (id: string) => void;
  onGoHosts?: () => void;
}

export const DashboardRecentTable = memo(function DashboardRecentTable({
  recentServers,
  filteredRecentServers,
  sessions,
  activeSessionId,
  hideSensitive,
  onConnect,
  onRemoveRecentConnection,
  onGoHosts,
}: DashboardRecentTableProps) {
  const { t } = useTranslation();

  if (recentServers.length === 0) {
    return (
      <EmptyState
        className="mt-[12vh]"
        icon={<Clock size={48} strokeWidth={1.5} />}
        text={t('暂无最近连接')}
        action={
          <div className="flex flex-col items-center gap-2">
            <div className="text-xs text-tertiary">
              {t('连接成功后会出现在这里，方便快速再连')}
            </div>
            {onGoHosts && (
              <Button variant="secondary" size="sm" onClick={onGoHosts}>
                {t('查看全部')}
              </Button>
            )}
          </div>
        }
      />
    );
  }

  if (filteredRecentServers.length === 0) {
    return <EmptyState className="mt-[12vh]" text={t('无匹配结果')} />;
  }

  return (
    <div className="server-table-container">
      <table className="server-table">
        <thead>
          <tr>
            <th style={{ width: 48 }}>#</th>
            <th>{t('别名')}</th>
            <th>{t('主机地址')}</th>
            <th>{t('用户名')}</th>
            <th>{t('分组')}</th>
            <th style={{ width: 88 }}>{t('操作')}</th>
          </tr>
        </thead>
        <tbody>
          {filteredRecentServers.map((server, index) => {
            const connected = sessions?.some((s) => s.serverId === server.id && s.status === 'connected');
            const active = sessions?.some((s) => s.serverId === server.id && s.id === activeSessionId);
            const displayName = server.name || server.host;
            const hostText = hideSensitive
              ? maskSensitiveText(server.host)
              : `${server.host}${server.port && server.port !== 22 ? `:${server.port}` : ''}`;
            const userText = hideSensitive ? maskSensitiveText(server.username) : (server.username || '');
            const groupText = server.group || t('未分组');
            return (
              <tr
                key={server.id}
                className={`server-table-row${active ? ' active' : ''}`}
                tabIndex={0}
                onClick={() => onConnect?.(server)}
                onKeyDown={(e) => {
                  if (e.target !== e.currentTarget) return;
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    onConnect?.(server);
                  }
                }}
              >
                <td className="recent-index">{index + 1}</td>
                <td className="recent-name">
                  <span className="recent-name-text">{displayName}</span>
                  {connected && (
                    <span className="recent-connected-badge">{t('已连接')}</span>
                  )}
                </td>
                <td className="recent-host">{hostText}</td>
                <td className="recent-user">{userText || '-'}</td>
                <td className="recent-group">{groupText}</td>
                <td>
                  <Button
                    type="button"
                    variant="danger"
                    size="sm"
                    onClick={(e) => {
                      e.stopPropagation();
                      onRemoveRecentConnection?.(server.id);
                    }}
                  >
                    <X size={12} />
                    {t('移除')}
                  </Button>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
});
