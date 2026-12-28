import { Eye, EyeOff, Monitor, Radio, Loader2 } from 'lucide-react';
import Tiptop from './Tiptop.tsx';
import { Z } from '../constants/zIndex';
import type { ConnectingServer } from '../hooks/useSessionConnections.ts';

interface ConnectingCardProps {
  connectingServer: ConnectingServer | null;
  hideSensitive?: boolean;
  onHideSensitiveToggle?: () => void;
  t: (key: string, vars?: Record<string, unknown>) => string;
  onCancel: () => void;
}

// 与首页服务器列表的隐藏规则保持一致：仅保留 @ . : / 空格 - 等分隔符
const maskSensitive = (text: string) => String(text || '').replace(/[^@.:/\s-]/g, '*');

export default function ConnectingCard({ connectingServer, hideSensitive = false, onHideSensitiveToggle, t, onCancel }: ConnectingCardProps) {
  if (!connectingServer) return null;
  const server = connectingServer.server;
  const host = server.host;
  const port = server.port || 22;
  const displayHost = hideSensitive ? maskSensitive(host) : host;
  const isPostAuthSlow = connectingServer.status === 'post-auth-slow';
  const message = connectingServer.message || t('正在建立 SSH 连接，请稍候...');

  return (
    <div
      className="absolute inset-0 flex items-center justify-center bg-scrim"
      style={{ zIndex: Z.FULLSCREEN_OVERLAY }}
    >
      <div className="w-[380px] rounded-[var(--radius-lg)] overflow-hidden bg-overlay border border-line shadow-xl pt-5 px-6 pb-[22px]">
        {/* 标题行：图标 + 名称 + 按钮 */}
        <div className="flex items-start gap-3.5 mb-[18px]">
          <div className="w-[42px] h-[42px] rounded-[var(--radius-md)] shrink-0 bg-[rgba(var(--danger-rgb),0.85)] flex items-center justify-center">
            <Monitor size={22} className="text-white" />
          </div>
          <div className="flex-1 min-w-0">
            <div className="text-lg font-bold text-primary mb-[3px]">
              {server.name || displayHost}
            </div>
            <div className="text-sm text-success font-mono">
              {t('SSH')} {hideSensitive ? displayHost : `${host}:${port}`}
            </div>
          </div>
          <div className="flex gap-2 shrink-0">
            {onHideSensitiveToggle && (
              <Tiptop text={hideSensitive ? t('显示敏感信息') : t('隐藏敏感信息')} placement="bottom">
                <button
                  className={`w-control h-8 flex items-center justify-center rounded-[var(--radius-sm)] cursor-pointer border transition-colors duration-[80ms] ${
                    hideSensitive
                      ? 'bg-warning-dim border-[rgba(var(--warning-rgb),0.35)] text-warning hover:bg-warning-dim'
                      : 'bg-sunken hover:bg-hover border-line text-secondary'
                  }`}
                  onClick={onHideSensitiveToggle}
                  aria-label={hideSensitive ? t('显示敏感信息') : t('隐藏敏感信息')}
                  aria-pressed={hideSensitive}
                >
                  {hideSensitive ? <Eye size={15} /> : <EyeOff size={15} />}
                </button>
              </Tiptop>
            )}
            <button
              className="px-3.5 py-[5px] text-sm rounded-[var(--radius-sm)] cursor-pointer bg-sunken hover:bg-hover border border-line text-secondary transition-colors duration-[80ms]"
              onClick={onCancel}
            >
              {t('取消')}
            </button>
          </div>
        </div>

        {/* 双进度条 */}
        <div className="flex items-center gap-2.5 mb-3.5">
          <div className="w-2.5 h-2.5 rounded-full bg-success shrink-0" />
          <div className="flex-1 h-1 rounded-sm bg-[var(--border-subtle)] overflow-hidden">
            <div
              className="h-full rounded-sm bg-success"
              style={{ animation: 'ssh-progress-indeterminate 1.4s ease-in-out infinite' }}
            />
          </div>
          <div className="shrink-0 text-md text-success"><Radio size={14} /></div>
          <div className="flex-1 h-1 rounded-sm bg-[var(--border-subtle)] overflow-hidden">
            <div
              className="h-full rounded-sm bg-success"
              style={{ animation: 'ssh-progress-indeterminate 1.4s ease-in-out 0.4s infinite' }}
            />
          </div>
          <div className="flex-none text-md text-muted"><Loader2 size={14} style={{ animation: 'spin 1.2s linear infinite' }} /></div>
        </div>

        {/* 提示文字 */}
        <div className={`text-sm flex items-start gap-1.5 leading-normal ${isPostAuthSlow ? 'text-warning' : 'text-secondary'}`}>
          <span className="inline-flex items-center mt-0.5" style={{ animation: 'spin 1.5s linear infinite' }}><Loader2 size={14} /></span>
          <span>
            {message}
            {isPostAuthSlow && (
              <span className="block text-muted mt-1">
                {t('仍在继续等待，总等待时间达到 30 秒后会自动断开。')}
              </span>
            )}
          </span>
        </div>
      </div>
    </div>
  );
}
