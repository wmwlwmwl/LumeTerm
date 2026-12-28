import { ChevronRight, Plus, RefreshCw, Trash2 } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal, Select, Switch } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import DockerKeyValueEditor from './DockerKeyValueEditor.tsx';
import type { DockerEngineKind } from './dockerEngine.ts';
import { useDockerOperationPending, useDockerOperationRevision } from './dockerOperationState.ts';
import { useDockerList } from './useDockerList.ts';
import {
  dockerNetworkGateway,
  dockerNetworkSubnet,
  dockerPayloadMessage,
  formatDockerTime,
  type DockerKeyValueRow,
  type DockerNetworkRow,
  type DockerPayload,
} from './dockerTypes.ts';

const BUILTIN_NETWORKS = new Set(['bridge', 'host', 'none']);

export default function DockerNetworksTab({ sessionId, engine = 'docker' }: { sessionId: string; engine?: DockerEngineKind }) {
  const { rows, loading, error, reload } = useDockerList<DockerNetworkRow>(sessionId, 'networks', (items) => items as DockerNetworkRow[]);
  const mutationPending = useDockerOperationPending(sessionId);
  const operationRevision = useDockerOperationRevision(sessionId);
  const seenOperationRevisionRef = useRef(operationRevision);
  const driverOptions = (engine === 'podman' ? ['bridge', 'macvlan', 'ipvlan'] : ['bridge', 'host', 'overlay', 'macvlan', 'ipvlan', 'none'])
    .map((value) => ({ value, label: value }));
  const [localBusy, setBusy] = useState(false);
  const busy = localBusy || mutationPending;
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState('');
  const [driver, setDriver] = useState('bridge');
  const [ipv4Subnet, setIpv4Subnet] = useState('');
  const [ipv4Gateway, setIpv4Gateway] = useState('');
  const [ipv4Range, setIpv4Range] = useState('');
  const [ipv6, setIpv6] = useState(false);
  const [ipv6Subnet, setIpv6Subnet] = useState('');
  const [ipv6Gateway, setIpv6Gateway] = useState('');
  const [ipv6Range, setIpv6Range] = useState('');
  const [internal, setInternal] = useState(false);
  const [attachable, setAttachable] = useState(false);
  const [labels, setLabels] = useState<DockerKeyValueRow[]>([]);
  const [options, setOptions] = useState<DockerKeyValueRow[]>([]);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());

  useEffect(() => {
    if (seenOperationRevisionRef.current === operationRevision) return;
    seenOperationRevisionRef.current = operationRevision;
    void reload();
  }, [operationRevision, reload]);

  const toggleExpanded = (key: string) => {
    setExpanded((current) => {
      const next = new Set(current);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  };

  const networkContainerNames = (row: DockerNetworkRow): string[] => Object.values(row.Containers || {})
    .map((item) => String(item?.Name || ''))
    .filter(Boolean)
    .sort();

  const run = async (action: string, params: Record<string, unknown>, confirmMessage?: string): Promise<boolean> => {
    if (mutationPending) return false;
    if (confirmMessage && !(await confirmDockerAction(confirmMessage))) {
      return false;
    }
    setBusy(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, action, params, engine);
    setBusy(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return false;
    }
    await reload();
    return true;
  };

  const resetForm = () => {
    setName('');
    setDriver('bridge');
    setIpv4Subnet('');
    setIpv4Gateway('');
    setIpv4Range('');
    setIpv6(false);
    setIpv6Subnet('');
    setIpv6Gateway('');
    setIpv6Range('');
    setInternal(false);
    setAttachable(false);
    setLabels([]);
    setOptions([]);
  };

  const handleCreate = async () => {
    if (!name.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    const ok = await run('network.create', {
      name: name.trim(),
      driver,
      ipv4Subnet,
      ipv4Gateway,
      ipv4Range,
      ipv6,
      // 关闭 IPv6 后隐藏的输入框不应继续提交。
      ipv6Subnet: ipv6 ? ipv6Subnet : '',
      ipv6Gateway: ipv6 ? ipv6Gateway : '',
      ipv6Range: ipv6 ? ipv6Range : '',
      internal,
      attachable: engine === 'podman' ? false : attachable,
      labels,
      options,
    });
    if (ok) {
      setCreateOpen(false);
      resetForm();
    }
  };

  return (
    <div className="docker-tab">
      <div className="docker-toolbar">
        <Button size="sm" variant="ghost" onClick={() => void reload()} disabled={loading || busy}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button size="sm" variant="primary" onClick={() => setCreateOpen(true)} disabled={busy}>
          <Plus size={13} /> {t('新增网络')}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          title={t('清理未使用的网络')}
          aria-label={t('清理未使用的网络')}
          disabled={busy || rows.length === 0}
          onClick={() => void run('network.prune', {}, t('确定清理未使用的网络吗？'))}
        >
          <Trash2 size={13} />
        </Button>
      </div>
      {!loading && !error && rows.length > 0 ? (
        <div className="docker-network-head" aria-hidden="true">
          <span />
          <span>{t('网络名称')}</span>
          <span>{t('驱动程序')}</span>
          <span>{t('关联容器数量')}</span>
          <span />
        </div>
      ) : null}
      {loading ? (
        <div className="docker-state">{t('加载中...')}</div>
      ) : error ? (
        <div className="docker-state docker-state-error">
          <div className="docker-error-text">{error}</div>
          <Button size="sm" onClick={() => void reload()}>{t('刷新')}</Button>
        </div>
      ) : rows.length === 0 ? (
        <div className="docker-state">{t('网络列表为空')}</div>
      ) : (
        <div className="docker-network-list">
          {rows.map((row) => {
            const key = String(row.Id || row.Name || '');
            const isOpen = expanded.has(key);
            const names = networkContainerNames(row);
            const containerCount = Object.keys(row.Containers || {}).length;
            const networkName = String(row.Name || '');
            const canDelete = !BUILTIN_NETWORKS.has(networkName) && !(engine === 'podman' && networkName === 'podman');
            const inUse = containerCount > 0;
            const deleteHint = inUse
              ? t('网络正在被容器使用，请先移除关联容器后再删除')
              : t('删除网络');
            return (
              <div className={`docker-network-row${isOpen ? ' open' : ''}`} key={key}>
                <div
                  className="docker-network-summary"
                  role="button"
                  tabIndex={0}
                  aria-expanded={isOpen}
                  onClick={() => toggleExpanded(key)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' || event.key === ' ') {
                      event.preventDefault();
                      toggleExpanded(key);
                    }
                  }}
                >
                  <ChevronRight size={14} className={`docker-network-chevron${isOpen ? ' open' : ''}`} />
                  <span className="docker-network-name" title={String(row.Name || '')}>{row.Name || '-'}</span>
                  <span className="docker-network-driver">{row.Driver || '-'}</span>
                  <span className="docker-network-count">{containerCount}</span>
                  <span className="docker-network-actions" onClick={(event) => event.stopPropagation()}>
                    {canDelete ? (
                      <button
                        type="button"
                        className="docker-icon-btn docker-icon-btn-danger"
                        title={deleteHint}
                        aria-label={deleteHint}
                        disabled={busy}
                        onClick={() => {
                          if (inUse) {
                            void alertDockerError(deleteHint);
                            return;
                          }
                          void run('network.remove', { id: row.Id }, t('确定删除网络 {name} 吗？', { name: row.Name || '' }));
                        }}
                      >
                        <Trash2 size={13} />
                      </button>
                    ) : null}
                  </span>
                </div>
                {isOpen ? (
                  <div className="docker-network-detail">
                    <div className="docker-network-detail-row">
                      <span className="docker-network-detail-label">{t('容器')}</span>
                      <div className="docker-network-chips">
                        {names.length === 0 ? <span className="docker-hint">{t('无关联容器')}</span> : names.map((name) => <span className="docker-chip" key={name}>{name}</span>)}
                      </div>
                    </div>
                    <div className="docker-network-detail-meta">
                      <span>{t('子网')}: {dockerNetworkSubnet(row)}</span>
                      <span>{t('网关')}: {dockerNetworkGateway(row)}</span>
                      <span>{t('作用域')}: {row.Scope || '-'}</span>
                      <span>{t('创建时间')}: {formatDockerTime(row.Created)}</span>
                      {row.Internal ? <span>{t('内部网络')}</span> : null}
                      {row.Attachable ? <span>{t('可连接')}</span> : null}
                    </div>
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
      <div className="docker-container-footer">
        <span>{t('共 {count} 项', { count: rows.length })}</span>
      </div>
      <Modal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        title={t('创建网络')}
        size="md"
        footer={(
          <>
            <Button size="sm" onClick={() => setCreateOpen(false)}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handleCreate()} disabled={busy}>{t('创建')}</Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('网络名称')}</span>
          <input id="docker-network-name" className="docker-input" value={name} onChange={(event) => setName(event.target.value)} />
        </label>
        <label className="docker-field">
          <span>{t('驱动')}</span>
                  <Select value={driver} onChange={setDriver} options={driverOptions} aria-label={t('驱动')} />
        </label>
        <div className="docker-grid-2">
          <label className="docker-field">
            <span>{t('子网')} (IPv4)</span>
            <input className="docker-input" value={ipv4Subnet} placeholder="172.16.10.0/24" onChange={(event) => setIpv4Subnet(event.target.value)} />
          </label>
          <label className="docker-field">
            <span>{t('网关')} (IPv4)</span>
            <input className="docker-input" value={ipv4Gateway} placeholder="172.16.10.254" onChange={(event) => setIpv4Gateway(event.target.value)} />
          </label>
        </div>
        <label className="docker-field">
          <span>{t('IP 范围')} (IPv4)</span>
          <input className="docker-input" value={ipv4Range} placeholder="172.16.10.0/24" onChange={(event) => setIpv4Range(event.target.value)} />
        </label>
        <div className="docker-row docker-inline-row">
          <span>{t('IPv6')}</span>
          <Switch checked={ipv6} onChange={() => setIpv6((value) => !value)} size="sm" aria-label={t('IPv6')} />
        </div>
        {ipv6 ? (
          <>
            <div className="docker-grid-2">
              <label className="docker-field">
                <span>{t('子网')} (IPv6)</span>
                <input className="docker-input" value={ipv6Subnet} placeholder="2408:400e::/48" onChange={(event) => setIpv6Subnet(event.target.value)} />
              </label>
              <label className="docker-field">
                <span>{t('网关')} (IPv6)</span>
                <input className="docker-input" value={ipv6Gateway} placeholder="2408:400e::1" onChange={(event) => setIpv6Gateway(event.target.value)} />
              </label>
            </div>
            <label className="docker-field">
              <span>{t('IP 范围')} (IPv6)</span>
              <input className="docker-input" value={ipv6Range} onChange={(event) => setIpv6Range(event.target.value)} />
            </label>
          </>
        ) : null}
        <div className="docker-row docker-inline-row">
          <span>{t('内部网络')}</span>
          <Switch checked={internal} onChange={() => setInternal((value) => !value)} size="sm" aria-label={t('内部网络')} />
          {engine !== 'podman' ? (
            <>
              <span>{t('可连接')}</span>
              <Switch checked={attachable} onChange={() => setAttachable((value) => !value)} size="sm" aria-label={t('可连接')} />
            </>
          ) : null}
        </div>
        <div className="docker-field">
          <span>{t('标签')}</span>
          <DockerKeyValueEditor items={labels} onChange={setLabels} />
        </div>
        <div className="docker-field">
          <span>{t('选项')}</span>
          <DockerKeyValueEditor items={options} onChange={setOptions} />
        </div>
      </Modal>
    </div>
  );
}
