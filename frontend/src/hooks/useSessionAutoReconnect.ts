import { useCallback, useEffect, useRef } from 'react';
import type * as config from '../../bindings/lumeterm/internal/config/models';
import type { SessionLike } from '../utils/sessionWorkspace.ts';

export function useSessionAutoReconnect(deps: {
  addToast: (message: string | Error, type?: string, duration?: number, actions?: unknown[]) => number;
  reconnectSession: (
    session: SessionLike,
    requestingTerminalId?: string,
    options?: { deferState?: boolean; quiet?: boolean },
  ) => Promise<unknown | null>;
  serversRef: React.RefObject<config.Connection[]>;
  sessionsRef: React.RefObject<SessionLike[]>;
  t: (key: string, vars?: Record<string, unknown>) => string;
}) {
  const { addToast, reconnectSession, serversRef, sessionsRef, t } = deps;

  // ── 断线自动重连(按服务器开关,默认关;指数退避,最多 10 次)────
  const AUTO_RECONNECT_MAX_ATTEMPTS = 10;
  const autoReconnectTimersRef = useRef<Map<string, { timer: number; attempt: number }>>(new Map());

  // 该会话对应的服务器是否开启了断线自动重连(本地/串口无 transport 断连语义,恒不启用)
  const isSessionAutoReconnectEnabled = useCallback((session: SessionLike) => {
    if (session.isLocal || session.isSerial) {
      return false;
    }
    const server = serversRef.current.find((sv) => sv.id === session.serverId);
    return !!server?.autoReconnect;
  }, [serversRef]);

  // 卸载时清掉所有挂起的重连定时器
  useEffect(() => () => {
    autoReconnectTimersRef.current.forEach((state) => window.clearTimeout(state.timer));
    autoReconnectTimersRef.current.clear();
  }, []);

  const cancelAutoReconnect = useCallback((sessionId: string) => {
    const state = autoReconnectTimersRef.current.get(sessionId);
    if (state) {
      window.clearTimeout(state.timer);
      autoReconnectTimersRef.current.delete(sessionId);
    }
  }, []);

  const scheduleAutoReconnect = useCallback((sessionId: string) => {
    const session = sessionsRef.current.find((s) => s.id === sessionId);
    if (!session || !isSessionAutoReconnectEnabled(session)) {
      return;
    }
    cancelAutoReconnect(sessionId);
    const state = { timer: 0, attempt: 0 };
    autoReconnectTimersRef.current.set(sessionId, state);
    const runAttempt = () => {
      if (!autoReconnectTimersRef.current.has(sessionId)) {
        return;
      }
      const current = sessionsRef.current.find((s) => s.id === sessionId);
      // 会话已删除、已被用户手动重连、正在等待主机密钥确认(connecting)、
      // 或服务器已关闭自动重连开关时终止
      if (!current || (current.status !== 'closed' && current.status !== 'error') || !isSessionAutoReconnectEnabled(current)) {
        autoReconnectTimersRef.current.delete(sessionId);
        return;
      }
      state.attempt += 1;
      const isFinalAttempt = state.attempt >= AUTO_RECONNECT_MAX_ATTEMPTS;
      void reconnectSession(current, undefined, { quiet: !isFinalAttempt }).then((result) => {
        // 期间被取消/替换则丢弃结果
        if (autoReconnectTimersRef.current.get(sessionId) !== state) {
          return;
        }
        if (result) {
          autoReconnectTimersRef.current.delete(sessionId);
          addToast(t('SSH 已自动重新连接'), 'success', 3000);
          return;
        }
        if (isFinalAttempt) {
          autoReconnectTimersRef.current.delete(sessionId);
          addToast(t('自动重连失败,已达最大重试次数,请手动重连'), 'error', 6000);
          return;
        }
        // 指数退避:2s 起步,封顶 30s
        const delay = Math.min(2000 * 2 ** (state.attempt - 1), 30000);
        state.timer = window.setTimeout(runAttempt, delay);
      });
    };
    state.timer = window.setTimeout(runAttempt, 2000);
  }, [addToast, cancelAutoReconnect, isSessionAutoReconnectEnabled, reconnectSession, sessionsRef, t]);

  return { cancelAutoReconnect, scheduleAutoReconnect };
}
