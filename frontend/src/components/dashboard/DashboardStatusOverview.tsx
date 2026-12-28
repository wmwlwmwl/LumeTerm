import { BarChart3, RefreshCw } from 'lucide-react';
import { memo } from 'react';
import type * as config from '../../../bindings/lumeterm/internal/config/models';
import type { ServerPingResult } from '../../hooks/useServerPing.ts';
import { useTranslation } from '../../i18n.ts';
import { cn } from '../../utils/cn.ts';
import Tiptop from '../Tiptop.tsx';
import { Button } from '../ui';

export interface DashboardStatusOverviewProps {
  servers: config.Connection[];
  pings: Record<string, ServerPingResult>;
  pingEnabled: boolean;
  isRefreshingPing: boolean;
  onRefreshPing: () => void;
}

export const DashboardStatusOverview = memo(function DashboardStatusOverview({
  servers,
  pings,
  pingEnabled,
  isRefreshingPing,
  onRefreshPing,
}: DashboardStatusOverviewProps) {
  const { t } = useTranslation();
  const total = servers.length;
  let online = 0;
  let offline = 0;
  for (const server of servers) {
    const ping = pings[server.id];
    if (!ping) continue;
    if (ping.online) online += 1;
    else offline += 1;
  }
  const onlinePercent = total > 0 ? Math.round((online / total) * 100) : 0;

  return (
    <div className="glass-card status-overview-box">
      <div className="card-header-icon-title">
        <span className="card-header-icon"><BarChart3 size={18} /></span>
        <span className="card-header-title">{t('系统状态')}</span>
        {pingEnabled && (
          <Tiptop text={t('刷新延迟')} placement="bottom">
            <Button
              variant="ghost"
              size="icon"
              className={cn('ml-auto btn-icon-spin', isRefreshingPing && 'spinning')}
              onClick={onRefreshPing}
              aria-label={t('刷新延迟')}
            >
              <RefreshCw size={14} />
            </Button>
          </Tiptop>
        )}
      </div>
      <div className="stats-grid">
        <div className="stat-item">
          <div className="stat-val">{total}</div>
          <div className="stat-lbl">{t('服务器总数')}</div>
        </div>
        <div className="stat-item">
          <div className="stat-val stat-online">{pingEnabled ? online : '—'}</div>
          <div className="stat-lbl">{t('在线节点')}</div>
        </div>
        <div className="stat-item">
          <div className="stat-val stat-offline">{pingEnabled ? offline : '—'}</div>
          <div className="stat-lbl">{t('离线节点')}</div>
        </div>
      </div>
      {pingEnabled && total > 0 && (
        <div
          className="status-ratio"
          role="img"
          aria-label={`${t('在线节点')} ${onlinePercent}%`}
        >
          <div className="status-ratio-bar">
            <span className="status-ratio-online" style={{ width: `${onlinePercent}%` }} />
          </div>
          <span className="status-ratio-label">{onlinePercent}%</span>
        </div>
      )}
    </div>
  );
});
