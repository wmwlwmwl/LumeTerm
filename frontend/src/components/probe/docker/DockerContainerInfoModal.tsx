import { useEffect, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Modal } from '../../ui';
import { inspectDockerResource } from './dockerApi.ts';
import { alertDockerError } from './dockerDialog.ts';
import { dockerPayloadMessage, formatDockerTime } from './dockerTypes.ts';

type InspectInfo = Record<string, any>;

export default function DockerContainerInfoModal({
  sessionId,
  containerId,
  open,
  onClose,
}: {
  sessionId: string;
  containerId: string;
  open: boolean;
  onClose: () => void;
}) {
  const [tab, setTab] = useState('basic');
  const [loading, setLoading] = useState(false);
  const [info, setInfo] = useState<InspectInfo | null>(null);
  const [raw, setRaw] = useState('');

  useEffect(() => {
    if (!open || !containerId) return;
    let cancelled = false;
    setTab('basic');
    setInfo(null);
    setRaw('');
    const load = async () => {
      setLoading(true);
      const payload = await inspectDockerResource(sessionId, 'containers', containerId);
      if (cancelled) return;
      setLoading(false);
      if (!payload.success) {
        await alertDockerError(dockerPayloadMessage(payload));
        return;
      }
      setRaw(String(payload.raw || ''));
      try {
        const parsed = JSON.parse(String(payload.raw || '[]'));
        setInfo(Array.isArray(parsed) ? parsed[0] || null : parsed);
      } catch {
        setInfo(null);
      }
    };
    void load();
    return () => {
      cancelled = true;
    };
  }, [open, containerId, sessionId]);

  const config = info?.Config || {};
  const host = info?.HostConfig || {};
  const state = info?.State || {};
  const networks = info?.NetworkSettings?.Networks || {};
  const mounts: Array<Record<string, any>> = Array.isArray(info?.Mounts) ? info.Mounts : [];
  const ports = info?.NetworkSettings?.Ports || {};
  const envLines: string[] = Array.isArray(config.Env) ? config.Env : [];
  const labelEntries: Array<[string, string]> = Object.entries(config.Labels || {}) as Array<[string, string]>;

  return (
    <Modal open={open} onClose={onClose} title={`${t('容器详情')} ${String(info?.Name || '').replace(/^\//, '')}`} size="lg">
      <div className="docker-form-tabs">
        <button type="button" className={`docker-form-tab${tab === 'basic' ? ' active' : ''}`} onClick={() => setTab('basic')}>{t('详情')}</button>
        <button type="button" className={`docker-form-tab${tab === 'raw' ? ' active' : ''}`} onClick={() => setTab('raw')}>{t('原始输出')}</button>
      </div>
      {loading ? <div className="docker-state">{t('加载中...')}</div> : null}
      {!loading && tab === 'raw' ? <pre className="docker-logs">{raw}</pre> : null}
      {!loading && tab === 'basic' && info ? (
        <div className="docker-info">
          <div className="docker-info-grid">
            {[
              [t('容器名称'), String(info.Name || '').replace(/^\//, '')],
              [t('容器 ID'), String(info.Id || '').slice(0, 12)],
              [t('镜像'), String(config.Image || '')],
              [t('状态'), String(state.Status || '')],
              [t('创建时间'), formatDockerTime(info.Created)],
              [t('启动时间'), formatDockerTime(state.StartedAt)],
              [t('重启策略'), String(host.RestartPolicy?.Name || '-')],
              [t('特权模式'), host.Privileged ? t('是') : t('否')],
              [t('网络'), Object.keys(networks).join(', ') || '-'],
              [t('命令'), (Array.isArray(config.Cmd) ? config.Cmd.join(' ') : '-')],
            ].map(([label, value]) => (
              <div className="docker-info-item" key={label}>
                <span>{label}</span>
                <strong>{value || '-'}</strong>
              </div>
            ))}
          </div>
          <div className="docker-info-section">
            <h4>{t('端口映射')}</h4>
            {Object.keys(ports).length === 0 ? <div className="docker-hint">{t('无')}</div> : (
              <div className="docker-info-kv">
                {Object.entries(ports).map(([containerPort, list]) => (
                  <div key={containerPort}><span>{containerPort}</span><strong>{(Array.isArray(list) ? list : []).map((item: any) => `${item.HostIp || '0.0.0.0'}:${item.HostPort}`).join(', ') || '-'}</strong></div>
                ))}
              </div>
            )}
          </div>
          <div className="docker-info-section">
            <h4>{t('挂载')}</h4>
            {mounts.length === 0 ? <div className="docker-hint">{t('无')}</div> : (
              <table className="docker-table">
                <thead><tr><th>{t('类型')}</th><th>{t('主机路径/卷')}</th><th>{t('容器路径')}</th><th>{t('读写')}</th></tr></thead>
                <tbody>
                  {mounts.map((mount, index) => (
                    <tr key={index}>
                      <td>{mount.Type || '-'}</td>
                      <td className="docker-cell-path">{mount.Type === 'volume' ? mount.Name : mount.Source || '-'}</td>
                      <td className="docker-cell-path">{mount.Destination || '-'}</td>
                      <td>{mount.RW === false ? t('只读') : t('读写')}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          <div className="docker-info-section">
            <h4>{t('环境变量')}</h4>
            {envLines.length === 0 ? <div className="docker-hint">{t('无')}</div> : <pre className="docker-logs docker-logs-sm">{envLines.join('\n')}</pre>}
          </div>
          <div className="docker-info-section">
            <h4>{t('标签')}</h4>
            {labelEntries.length === 0 ? <div className="docker-hint">{t('无')}</div> : <pre className="docker-logs docker-logs-sm">{labelEntries.map(([key, value]) => `${key}=${value}`).join('\n')}</pre>}
          </div>
        </div>
      ) : null}
    </Modal>
  );
}
