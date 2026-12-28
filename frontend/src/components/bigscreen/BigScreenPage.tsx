import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Check, ChevronDown, Copy, Eye, EyeOff, ListChecks, Maximize, Minimize, Minus, Monitor, MonitorUp, RefreshCw, Square, X } from 'lucide-react';
import { System, Window } from '@wailsio/runtime';
import { useTranslation, type LanguageCode } from '../../i18n.ts';
import { Z } from '../../constants/zIndex.ts';
import { cn } from '../../utils/cn.ts';
import { isUnsupportedMonitorSession, resolveSessionLiveTerminalId, type SessionLike } from '../../utils/sessionWorkspace.ts';
import useIsWindowMaximized from '../../hooks/useIsWindowMaximized.ts';
import { toggleWindowMaximise } from '../../hooks/useWindowState.ts';
import { maskSensitiveText } from '../dashboard/dashboardTypes.ts';
import type * as config from '../../../bindings/lumeterm/internal/config/models';
import { BigScreenServerCard } from './BigScreenServerCard.tsx';
import { useBigScreenData } from './useBigScreenData.ts';
import {
  BIG_SCREEN_SELECTED_KEY,
  BIG_SCREEN_SEEN_KEY,
  readStringSet,
  writeStringSet,
  type BigScreenTarget,
} from './bigScreenTypes.ts';
import { mergeBigScreenSelection } from './bigScreenSelection.ts';

/** 会话的最小形状（来自 useAppSessionHub 的 connectedSessions） */
interface BigScreenSessionLike {
  id?: string;
  terminals?: Array<{ id?: string; label?: string }>;
  serverId?: unknown;
  serverName?: unknown;
  host?: unknown;
  isLocal?: unknown;
  shellPath?: unknown;
  isSerial?: unknown;
}

export interface BigScreenPageProps {
  visible: boolean;
  servers: config.Connection[];
  sessions: BigScreenSessionLike[];
  hideSensitive: boolean;
  onToggleHideSensitive: () => void;
  onCloseWindow: () => Promise<void> | void;
  onClose: () => void;
  onGoHome: () => void;
}

const buildTargets = (sessions: BigScreenSessionLike[], servers: config.Connection[]): BigScreenTarget[] => {
  const seen = new Set<string>();
  const serverById = new Map(servers.map((server) => [server.id, server]));
  const targets: BigScreenTarget[] = [];
  sessions.forEach((session) => {
    const sessionId = resolveSessionLiveTerminalId(session);
    if (!sessionId) return;
    if (session.isSerial === true || isUnsupportedMonitorSession(session as SessionLike)) return;
    const serverId = typeof session.serverId === 'string' && session.serverId ? session.serverId : sessionId;
    if (seen.has(serverId)) return;
    seen.add(serverId);
    const server = serverById.get(serverId);
    targets.push({
      sessionId,
      serverId,
      name: String(session.serverName || server?.name || server?.host || fallbackName(serverId)),
      host: String(session.host || server?.host || ''),
      username: String(server?.username || ''),
      isLocal: session.isLocal === true,
    });
  });
  return targets;
};

const fallbackName = (serverId: string) => serverId.slice(0, 8);

if (import.meta.env.DEV) {
  const checkTargets = buildTargets([
    { id: 'local-pwsh', isLocal: true, shellPath: 'pwsh.exe' },
    { id: 'serial', isSerial: true },
    { id: 'ssh', serverId: 'ssh', isLocal: false },
  ], [{ id: 'ssh', name: 'SSH', host: 'example.com' } as config.Connection]);
  if (checkTargets.length !== 1 || checkTargets[0].serverId !== 'ssh') {
    throw new Error('数据大屏目标筛选自检失败');
  }
}

/** 选中集合：新连接自动上屏；手动取消的选择在断开重连后仍然生效 */
function useBigScreenSelection(targets: BigScreenTarget[], visible: boolean) {
  const [selected, setSelected] = useState<Set<string>>(() => readStringSet(BIG_SCREEN_SELECTED_KEY));

  useEffect(() => {
    if (!visible || targets.length === 0) return;
    const seen = readStringSet(BIG_SCREEN_SEEN_KEY);
    const nextSeen = new Set(seen);
    targets.forEach((target) => nextSeen.add(target.serverId));
    writeStringSet(BIG_SCREEN_SEEN_KEY, nextSeen);
    setSelected((prev) => mergeBigScreenSelection(prev, targets, seen));
  }, [visible, targets]);

  useEffect(() => {
    writeStringSet(BIG_SCREEN_SELECTED_KEY, selected);
  }, [selected]);

  const toggle = useCallback((serverId: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(serverId)) next.delete(serverId);
      else next.add(serverId);
      return next;
    });
  }, []);

  const selectAll = useCallback((all: BigScreenTarget[]) => {
    const next = new Set(all.map((target) => target.serverId));
    setSelected(next);
  }, []);

  const clearAll = useCallback(() => {
    const next = new Set<string>();
    setSelected(next);
  }, []);

  return { selected, toggle, selectAll, clearAll };
}

function BigScreenClock({ lang }: { lang: LanguageCode }) {
  const [now, setNow] = useState(() => new Date());

  useEffect(() => {
    const timer = window.setInterval(() => setNow(new Date()), 1000);
    return () => clearInterval(timer);
  }, []);

  return (
    <div className="bs-clock">
      <div className="bs-clock-time">{now.toLocaleTimeString(lang, { hour12: false })}</div>
      <div className="bs-clock-date">{now.toLocaleDateString(lang, { month: 'short', day: 'numeric', weekday: 'short' })}</div>
    </div>
  );
}

export default function BigScreenPage({ visible, servers, sessions, hideSensitive, onToggleHideSensitive, onCloseWindow, onClose, onGoHome }: BigScreenPageProps) {
  const { t, lang } = useTranslation();
  const targets = useMemo(() => (visible ? buildTargets(sessions, servers) : []), [visible, sessions, servers]);
  const { selected, toggle, selectAll, clearAll } = useBigScreenSelection(targets, visible);
  const selectedTargets = useMemo(
    () => targets.filter((target) => selected.has(target.serverId)),
    [targets, selected],
  );
  const [isFullscreen, setIsFullscreen] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);
  const maximized = useIsWindowMaximized();
  const pickerRef = useRef<HTMLDivElement | null>(null);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const restoreFocusRef = useRef<HTMLElement | null>(null);
  const fullscreenActionRef = useRef(false);
  const wailsRuntime = System.IsDesktop();
  const { data, staticInfo, intervalSec } = useBigScreenData(selectedTargets, visible);

  useEffect(() => {
    if (!visible) return;
    restoreFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    rootRef.current?.focus();
    return () => {
      const element = restoreFocusRef.current;
      if (element && element.isConnected) element.focus();
      restoreFocusRef.current = null;
    };
  }, [visible]);

  // 同步浏览器全屏状态（桌面端 wails 全屏以本地状态为准）
  useEffect(() => {
    const handler = () => setIsFullscreen(!!document.fullscreenElement);
    document.addEventListener('fullscreenchange', handler);
    return () => document.removeEventListener('fullscreenchange', handler);
  }, []);

  useEffect(() => {
    if (!visible || !wailsRuntime) return;
    fullscreenActionRef.current = false;
    let mounted = true;
    const sync = () => {
      Promise.resolve()
        .then(() => Window.IsFullscreen())
        .then((fullscreen) => {
          if (mounted && !fullscreenActionRef.current) setIsFullscreen(fullscreen === true);
        })
        .catch(() => { /* 旧版运行时不支持查询时，以本地切换状态为准。 */ });
    };
    sync();
    const timer = window.setInterval(sync, 500);
    return () => {
      mounted = false;
      clearInterval(timer);
    };
  }, [visible, wailsRuntime]);

  const handleClose = useCallback(() => {
    if (wailsRuntime) {
      if (isFullscreen) {
        void Window.UnFullscreen().catch(() => {});
      }
    } else if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => { /* 忽略 */ });
    }
    fullscreenActionRef.current = true;
    setIsFullscreen(false);
    setPickerOpen(false);
    onClose();
  }, [isFullscreen, wailsRuntime, onClose]);

  const handleGoHome = useCallback(() => {
    handleClose();
    onGoHome();
  }, [handleClose, onGoHome]);

  const handleToggleFullscreen = useCallback(() => {
    try {
      fullscreenActionRef.current = true;
      if (wailsRuntime) {
        const nextFullscreen = !isFullscreen;
        if (!nextFullscreen) fullscreenActionRef.current = false;
        setIsFullscreen(nextFullscreen);
        if (nextFullscreen) void Window.Fullscreen().catch(() => {});
        else void Window.UnFullscreen().catch(() => {});
      } else if (document.fullscreenElement) {
        document.exitFullscreen().then(() => setIsFullscreen(false)).catch(() => { /* 忽略 */ });
      } else {
        document.documentElement.requestFullscreen()
          .then(() => setIsFullscreen(true))
          .catch(() => setIsFullscreen(false));
      }
    } catch (_) { /* 忽略 */ }
  }, [isFullscreen, wailsRuntime]);

  // Esc 分层退出：选择器 → 全屏（浏览器原生退全屏 / wails 手动退） → 关闭大屏
  useEffect(() => {
    if (!visible) return;
    const handler = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      if (pickerOpen) {
        setPickerOpen(false);
        return;
      }
      if (wailsRuntime && isFullscreen) {
        void Window.UnFullscreen().catch(() => {});
        setIsFullscreen(false);
        return;
      }
      if (document.fullscreenElement) return;
      handleClose();
    };
    window.addEventListener('keydown', handler);
    return () => window.removeEventListener('keydown', handler);
  }, [visible, pickerOpen, isFullscreen, wailsRuntime, handleClose]);

  // 点击选择器外部关闭
  useEffect(() => {
    if (!pickerOpen) return;
    const handler = (event: MouseEvent) => {
      if (pickerRef.current && !pickerRef.current.contains(event.target as Node)) {
        setPickerOpen(false);
      }
    };
    document.addEventListener('mousedown', handler);
    return () => document.removeEventListener('mousedown', handler);
  }, [pickerOpen]);

  if (!visible) return null;

  const hasTargets = targets.length > 0;
  const hasSelection = selectedTargets.length > 0;

  return (
    <div
      ref={rootRef}
      className="bs-root"
      style={{ zIndex: Z.FULLSCREEN_OVERLAY }}
      role="dialog"
      aria-modal="true"
      aria-label={t('数据大屏')}
      tabIndex={-1}
      onKeyDown={(event) => {
        if (event.key !== 'Tab') return;
        const focusable = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(
          'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
        ));
        if (focusable.length === 0) {
          event.preventDefault();
          event.currentTarget.focus();
          return;
        }
        const first = focusable[0];
        const last = focusable[focusable.length - 1];
        if (event.shiftKey && document.activeElement === first) {
          event.preventDefault();
          last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
          event.preventDefault();
          first.focus();
        }
      }}
    >
      <div className="bs-bg" aria-hidden="true" />

      <header
        className="bs-header"
        onDoubleClick={(event) => {
          if (!wailsRuntime) return;
          if ((event.target as HTMLElement).closest('button')) return;
          void toggleWindowMaximise();
        }}
      >
        <div className="bs-header-brand">
          <span className="bs-brand-icon"><MonitorUp size={18} /></span>
          <div className="bs-header-titles">
            <h1 className="bs-title">{t('数据大屏')}</h1>
            <span className="bs-subtitle">
              {hasTargets
                ? t('已选 {count}/{total} 台服务器 · {interval}s 刷新', { count: selectedTargets.length, total: targets.length, interval: intervalSec })
                : t('多服务器实时监控大屏')}
            </span>
          </div>
        </div>

        <div className="bs-header-right">
          <BigScreenClock lang={lang} />

          <button
            type="button"
            className={cn('bs-btn bs-icon-btn', hideSensitive && 'is-active')}
            onClick={onToggleHideSensitive}
            aria-label={hideSensitive ? t('显示敏感信息') : t('隐藏敏感信息')}
            aria-pressed={hideSensitive}
            title={hideSensitive ? t('显示敏感信息') : t('隐藏敏感信息')}
          >
            {hideSensitive ? <Eye size={15} /> : <EyeOff size={15} />}
          </button>

          {hasTargets && (
            <div className="bs-picker-wrap" ref={pickerRef}>
              <button
                type="button"
                className={cn('bs-btn', pickerOpen && 'is-active')}
                onClick={() => setPickerOpen((prev) => !prev)}
                aria-haspopup="true"
                aria-expanded={pickerOpen}
              >
                <ListChecks size={14} />
                <span>{t('选择服务器')}</span>
                <ChevronDown size={13} className={cn('bs-caret', pickerOpen && 'is-open')} />
              </button>
              {pickerOpen && (
                <div className="bs-picker">
                  <div className="bs-picker-actions">
                    <button type="button" className="bs-link-btn" onClick={() => selectAll(targets)}>{t('全选')}</button>
                    <button type="button" className="bs-link-btn" onClick={clearAll}>{t('清空')}</button>
                  </div>
                  <div className="bs-picker-list">
                    {targets.map((target) => {
                      const checked = selected.has(target.serverId);
                      const nameText = hideSensitive && target.name === target.host ? maskSensitiveText(target.name) : target.name;
                      const hostText = target.host
                        ? (hideSensitive ? maskSensitiveText(target.host) : target.host)
                        : (target.isLocal ? t('本机') : '');
                      return (
                        <button
                          key={target.serverId}
                          type="button"
                          className="bs-picker-item"
                          onClick={() => toggle(target.serverId)}
                          role="checkbox"
                          aria-checked={checked}
                        >
                          <span className={cn('bs-check', checked && 'is-checked')}>
                            {checked && <Check size={11} />}
                          </span>
                          <span className="bs-picker-name" title={nameText}>{nameText}</span>
                          <span className="bs-picker-host" title={hideSensitive ? '' : target.host}>{hostText}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}
            </div>
          )}

          <button
            type="button"
            className="bs-btn"
            onClick={handleToggleFullscreen}
            aria-label={isFullscreen ? t('退出全屏') : t('全屏')}
          >
            {isFullscreen ? <Minimize size={14} /> : <Maximize size={14} />}
            <span>{isFullscreen ? t('退出全屏') : t('全屏')}</span>
          </button>
          <button type="button" className="bs-btn" onClick={handleClose} aria-label={t('退出大屏')}>
            <X size={14} />
            <span>{t('退出大屏')}</span>
          </button>

          {wailsRuntime && (
            <>
              <div className="bs-win-divider" aria-hidden="true" />
              <button
                type="button"
                className="bs-btn bs-win-btn"
                onClick={() => { void Window.Minimise().catch(() => {}); }}
                aria-label={t('最小化')}
                title={t('最小化')}
              >
                <Minus size={14} />
              </button>
              <button
                type="button"
                className="bs-btn bs-win-btn"
                onClick={() => { void toggleWindowMaximise(); }}
                aria-label={maximized ? t('还原') : t('最大化')}
                title={maximized ? t('还原') : t('最大化')}
              >
                {maximized ? <Copy size={13} /> : <Square size={13} />}
              </button>
              <button
                type="button"
                className="bs-btn bs-win-btn is-close"
                onClick={() => { void onCloseWindow(); }}
                aria-label={t('关闭')}
                title={t('关闭')}
              >
                <X size={14} />
              </button>
            </>
          )}
        </div>
      </header>

      <main className="bs-body">
        {!hasTargets ? (
          <div className="bs-empty">
            <span className="bs-empty-icon"><Monitor size={44} /></span>
            <div className="bs-empty-title">{t('暂无已连接的服务器')}</div>
            <div className="bs-empty-text">{t('连接服务器后将自动出现在大屏')}</div>
            <button type="button" className="bs-btn is-primary" onClick={handleGoHome}>
              <RefreshCw size={14} />
              <span>{t('返回主页')}</span>
            </button>
          </div>
        ) : !hasSelection ? (
          <div className="bs-empty">
            <span className="bs-empty-icon"><ListChecks size={44} /></span>
            <div className="bs-empty-title">{t('未选择任何服务器')}</div>
            <button type="button" className="bs-btn is-primary" onClick={() => selectAll(targets)}>
              {t('全选')}
            </button>
          </div>
        ) : (
          <div className={cn('bs-grid', selectedTargets.length === 1 && 'is-single')}>
            {selectedTargets.map((target) => (
              <BigScreenServerCard
                key={target.serverId}
                target={target}
                point={data[target.serverId]}
                staticInfo={staticInfo[target.serverId]}
                hideSensitive={hideSensitive}
              />
            ))}
          </div>
        )}
      </main>
    </div>
  );
}
