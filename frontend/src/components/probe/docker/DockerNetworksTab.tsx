import { Plus, RefreshCw, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal, Select, Switch } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import { DockerTable } from './DockerTable.tsx';
import DockerKeyValueEditor from './DockerKeyValueEditor.tsx';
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
const DRIVER_OPTIONS = ['bridge', 'host', 'overlay', 'macvlan', 'ipvlan', 'none'].map((value) => ({ value, label: value }));

export default function DockerNetworksTab({ sessionId }: { sessionId: string }) {
  const { rows, loading, error, reload } = useDockerList<DockerNetworkRow>(sessionId, 'networks', (items) => items as DockerNetworkRow[]);
  const [busy, setBusy] = useState(false);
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

  const run = async (action: string, params: Record<string, unknown>, confirmMessage?: string): Promise<boolean> => {
    if (confirmMessage && !(await confirmDockerAction(confirmMessage))) {
      return false;
    }
    setBusy(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, action, params);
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
      ipv6Subnet,
      ipv6Gateway,
      ipv6Range,
      internal,
      attachable,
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
          <Plus size={13} /> {t('创建网络')}
        </Button>
        <Button
          size="sm"
          variant="danger"
          disabled={busy || rows.length === 0}
          onClick={() => void run('network.prune', {}, t('确定清理未使用的网络吗？'))}
        >
          <Trash2 size={13} /> {t('清理网络')}
        </Button>
      </div>
      <DockerTable
        columns={[
          { key: 'name', title: t('名称'), render: (row) => row.Name || '-' },
          { key: 'driver', title: t('驱动'), render: (row) => row.Driver || '-' },
          { key: 'scope', title: t('作用域'), render: (row) => row.Scope || '-' },
          { key: 'subnet', title: t('子网'), render: (row) => dockerNetworkSubnet(row) },
          { key: 'gateway', title: t('网关'), render: (row) => dockerNetworkGateway(row) },
          { key: 'created', title: t('创建时间'), render: (row) => formatDockerTime(row.Created) },
        ]}
        rows={rows}
        rowKey={(row) => String(row.Id || row.Name || '')}
        loading={loading}
        error={error}
        emptyText={t('网络列表为空')}
        onRetry={() => void reload()}
        actions={(row) => (
          <Button
            size="sm"
            variant="danger"
            disabled={busy || BUILTIN_NETWORKS.has(String(row.Name || ''))}
            onClick={() => void run('network.remove', { id: row.Id }, t('确定删除网络 {name} 吗？', { name: row.Name || '' }))}
          >
            {t('删除')}
          </Button>
        )}
      />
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
          <Select value={driver} onChange={setDriver} options={DRIVER_OPTIONS} aria-label={t('驱动')} />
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
          <span>{t('可连接')}</span>
          <Switch checked={attachable} onChange={() => setAttachable((value) => !value)} size="sm" aria-label={t('可连接')} />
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
