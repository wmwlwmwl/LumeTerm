import { useEffect, useState } from 'react';
import { ArrowLeftRight, Check, CircleAlert, Clipboard, Eye, EyeOff, Monitor } from 'lucide-react';
import type { I18nKey } from '../../i18n.ts';
import { writeClipboardText } from '../../utils/terminalHelpers.ts';
import Tiptop from '../Tiptop.tsx';
import { Card } from './ProbeVisuals.tsx';
import { maskAddress, persistProbeHideIP, type ProbeInfo } from './probeTypes.ts';

export interface ProbeHeaderProps {
  t: (key: I18nKey) => string;
  info: ProbeInfo;
  displayIP: string;
  hideIP: boolean;
  onOpenPortForward?: () => void;
  portForwardCount?: number;
}

export function ProbeHeader({
  t,
  info,
  displayIP,
  hideIP,
  onOpenPortForward,
  portForwardCount = 0,
}: ProbeHeaderProps) {
  const osParts = info.os?.split(' ') || ['Linux'];
  const [copyFeedback, setCopyFeedback] = useState<{ success: boolean } | null>(null);
  const copyFeedbackText = copyFeedback && t(copyFeedback.success ? '已复制' : '复制失败');
  const CopyIcon = copyFeedback ? (copyFeedback.success ? Check : CircleAlert) : Clipboard;

  useEffect(() => {
    if (!copyFeedback) return;
    const timer = window.setTimeout(() => setCopyFeedback(null), 2000);
    return () => window.clearTimeout(timer);
  }, [copyFeedback]);

  const handleCopyIP = async () => {
    setCopyFeedback(null);
    try {
      await writeClipboardText(displayIP);
      setCopyFeedback({ success: true });
    } catch {
      setCopyFeedback({ success: false });
    }
  };

  return (
    <Card className="probe-header-card">
      <div className="probe-host-row">
        <div className="probe-host-title">
          <Monitor size={14} />
          <span>{t('系统监控')}</span>
        </div>
        {onOpenPortForward && (
          <Tiptop text={t('端口映射')} placement="bottom">
            <button
              type="button"
              onClick={onOpenPortForward}
              aria-label={t('端口映射')}
              className="probe-icon-btn inline-flex items-center gap-1"
            >
              <ArrowLeftRight size={13} />
              {portForwardCount > 0 && (
                <span className="min-w-[14px] px-1 rounded-full bg-accent text-white text-[9px] leading-[14px] font-semibold text-center">
                  {portForwardCount}
                </span>
              )}
            </button>
          </Tiptop>
        )}
      </div>
      {displayIP && (
        <div className="probe-ip-actions">
          <span className="probe-ip-chip" title={hideIP ? '' : displayIP}>
            {hideIP ? maskAddress(displayIP) : displayIP}
          </span>
          <span role="status" className="sr-only">{copyFeedbackText}</span>
          <Tiptop text={copyFeedbackText ?? t('复制主机地址')} forceVisible={copyFeedback !== null} placement="bottom">
            <button type="button" onClick={handleCopyIP} aria-label={t('复制主机地址')} className="probe-icon-btn">
              <CopyIcon size={13} className={copyFeedback ? (copyFeedback.success ? 'text-success' : 'text-danger') : undefined} />
            </button>
          </Tiptop>
          <Tiptop text={hideIP ? t('显示 IP') : t('隐藏 IP')} placement="bottom">
            <button onClick={() => persistProbeHideIP(!hideIP)} aria-label={hideIP ? t('显示 IP') : t('隐藏 IP')} className="probe-icon-btn">
              {hideIP ? <Eye size={13} /> : <EyeOff size={13} />}
            </button>
          </Tiptop>
        </div>
      )}
      <div className="probe-system-grid">
        <div className="probe-os-row">
          <span className="probe-os-chip">{osParts[0]}</span>
          <span className="probe-os-detail" title={info.os}>
            {info.os?.replace(osParts[0], '').trim() || info.os}
          </span>
        </div>
        <span title={`${t('时区')} ${info.timezone}`}>
          {t('时区')} <b>{info.timezone}</b>
        </span>
        <span title={`${t('运行')} ${info.uptime}`}>
          {t('运行')} <b>{info.uptime}</b>
        </span>
      </div>
    </Card>
  );
}
