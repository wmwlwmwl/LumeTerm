import { Plus, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal, Select, Switch } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { inspectDockerResource, listDockerResources, runDockerOperation } from './dockerApi.ts';
import type { DockerEngineKind } from './dockerEngine.ts';
import DockerKeyValueEditor from './DockerKeyValueEditor.tsx';
import {
  dockerPayloadMessage,
  EMPTY_CONTAINER_SPEC,
  type DockerContainerSpec,
  type DockerKeyValueRow,
  type DockerMountRow,
  type DockerNetworkRow,
  type DockerPortRow,
  type DockerUlimitRow,
} from './dockerTypes.ts';

const PROTOCOL_OPTIONS = ['tcp', 'udp', 'sctp'].map((value) => ({ value, label: value }));

interface DockerNetworkEndpointValues {
  staticIP: string;
  staticIPv6: string;
  networkAliases: string[];
}

function emptyNetworkEndpoint(): DockerNetworkEndpointValues {
  return { staticIP: '', staticIPv6: '', networkAliases: [] };
}

function emptyNetworkEndpointMap(): Record<string, DockerNetworkEndpointValues> {
  return Object.create(null) as Record<string, DockerNetworkEndpointValues>;
}

function networkEndpointFor(endpoints: Record<string, DockerNetworkEndpointValues>, name: string): DockerNetworkEndpointValues {
  return Object.prototype.hasOwnProperty.call(endpoints, name) ? endpoints[name] : emptyNetworkEndpoint();
}

function cloneNetworkEndpointMap(endpoints: Record<string, DockerNetworkEndpointValues>): Record<string, DockerNetworkEndpointValues> {
  const next = emptyNetworkEndpointMap();
  Object.keys(endpoints).forEach((name) => {
    next[name] = endpoints[name];
  });
  return next;
}

function quoteCommandArg(value: string): string {
  // 空参数必须显式写成 ""，否则回填再拆分时会被丢掉。
  if (value === '') return '""';
  return /[\s"'\\$`]/.test(value) ? `"${value.replace(/["\\$`]/g, '\\$&')}"` : value;
}

function networkEndpointsFromInspect(
  info: Record<string, unknown>,
  containerName: string,
  containerId: string,
): Record<string, DockerNetworkEndpointValues> {
  const networks = (info.NetworkSettings as Record<string, unknown> | undefined)?.Networks as
    Record<string, Record<string, unknown>> | undefined || {};
  const shortContainerId = containerId.slice(0, 12);
  const endpoints = emptyNetworkEndpointMap();
  Object.entries(networks).forEach(([networkName, rawEndpoint]) => {
    const endpoint = rawEndpoint || {};
    const ipam = (endpoint.IPAMConfig || {}) as Record<string, unknown>;
    const aliases = Array.isArray(endpoint.Aliases)
      ? (endpoint.Aliases as unknown[])
        .map(String)
        .filter((alias) => alias !== containerName && alias !== containerId && alias !== shortContainerId)
      : [];
    endpoints[networkName] = {
      staticIP: String(ipam.IPv4Address || ''),
      staticIPv6: String(ipam.IPv6Address || ''),
      networkAliases: aliases,
    };
  });
  return endpoints;
}

function formStateFromInspect(info: Record<string, unknown>): {
  spec: DockerContainerSpec;
  endpoints: Record<string, DockerNetworkEndpointValues>;
  autoRemove: boolean;
} {
  const config = (info.Config || {}) as Record<string, unknown>;
  const host = (info.HostConfig || {}) as Record<string, unknown>;
  const networks = (info.NetworkSettings as Record<string, unknown> | undefined)?.Networks as Record<string, Record<string, unknown>> | undefined || {};
  const containerName = String(info.Name || '').replace(/^\//, '');
  const containerId = String(info.Id || '');
  const shortContainerId = containerId.slice(0, 12);
  const endpoints = networkEndpointsFromInspect(info, containerName, containerId);
  const hostNetworkMode = String(host.NetworkMode || '');
  const specialHostNetworkMode = hostNetworkMode === 'host' || hostNetworkMode === 'none' || hostNetworkMode.startsWith('container:');
  const networkName = specialHostNetworkMode
    ? hostNetworkMode
    : (hostNetworkMode && Object.prototype.hasOwnProperty.call(networks, hostNetworkMode)
      ? hostNetworkMode
      : Object.keys(networks)[0] || '');
  const endpoint = networkEndpointFor(endpoints, networkName);
  const ports: DockerPortRow[] = [];
  const bindings = (host.PortBindings || {}) as Record<string, Array<Record<string, unknown>>>;
  Object.entries(bindings).forEach(([containerPort, list]) => {
    const [port, protocol] = containerPort.split('/');
    (Array.isArray(list) ? list : []).forEach((binding) => {
      ports.push({
        Host: String(binding.HostPort || ''),
        Container: String(port || ''),
        Protocol: protocol || 'tcp',
        HostIP: String(binding.HostIp || ''),
      });
    });
  });
  const volumes: DockerMountRow[] = (Array.isArray(info.Mounts) ? info.Mounts : []).map((mount) => {
    const item = mount as Record<string, unknown>;
    return {
      Host: String(item.Type === 'volume' ? item.Name : item.Source || ''),
      Container: String(item.Destination || ''),
      Mode: item.RW === false ? 'ro' : 'rw',
    };
  });
  const env: DockerKeyValueRow[] = (Array.isArray(config.Env) ? config.Env : []).map((line) => {
    const text = String(line || '');
    const index = text.indexOf('=');
    return { Key: index >= 0 ? text.slice(0, index) : text, Value: index >= 0 ? text.slice(index + 1) : '' };
  });
  const labels: DockerKeyValueRow[] = Object.entries((config.Labels || {}) as Record<string, unknown>)
    .map(([Key, Value]) => ({ Key, Value: String(Value ?? '') }));
  const devices = (Array.isArray(host.Devices) ? host.Devices : []).map((device) => {
    const item = device as Record<string, unknown>;
    return [item.PathOnHost, item.PathInContainer, item.CgroupPermissions].filter(Boolean).join(':');
  });
  const ulimits: DockerUlimitRow[] = (Array.isArray(host.Ulimits) ? host.Ulimits : []).map((limit) => {
    const item = limit as Record<string, unknown>;
    return { Name: String(item.Name || ''), Soft: String(item.Soft ?? ''), Hard: String(item.Hard ?? '') };
  });
  const restart = host.RestartPolicy as Record<string, unknown> | undefined;
  const rawHostname = String(config.Hostname || '');
  const spec: DockerContainerSpec = {
    name: containerName,
    image: String(config.Image || ''),
    command: (Array.isArray(config.Cmd) ? config.Cmd : []).map(String).map(quoteCommandArg).join(' '),
    restartPolicy: String(restart?.Name || ''),
    tty: Boolean(config.Tty),
    openStdin: Boolean(config.OpenStdin),
    autoRemove: Boolean(host.AutoRemove),
    privileged: Boolean(host.Privileged),
    init: Boolean(host.Init),
    readOnlyRootfs: Boolean(host.ReadonlyRootfs),
    // Docker 未显式设置主机名时会把容器短 ID 当作 Hostname；编辑时不能把它
    // 固定成新容器的显式主机名。
    // 共享网络命名空间的容器必须继承目标容器的主机名，不能作为 --hostname 回传。
    hostname: hostNetworkMode.startsWith('container:') || rawHostname === shortContainerId || rawHostname === containerId
      ? ''
      : rawHostname,
    network: networkName,
    networkMode: hostNetworkMode,
    staticIP: endpoint.staticIP,
    staticIPv6: endpoint.staticIPv6,
    networkAliases: endpoint.networkAliases,
    dns: (Array.isArray(host.Dns) ? host.Dns : []).map(String),
    extraHosts: (Array.isArray(host.ExtraHosts) ? host.ExtraHosts : []).map(String),
    ports,
    volumes,
    env,
    labels,
    devices,
    ulimits,
  };
  return { spec, endpoints, autoRemove: Boolean(host.AutoRemove) };
}

export default function DockerContainerFormModal({
  sessionId,
  engine = 'docker',
  open,
  editId,
  initialImage = '',
  onClose,
  onSaved,
}: {
  sessionId: string;
  engine?: DockerEngineKind;
  open: boolean;
  editId: string;
  initialImage?: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [tab, setTab] = useState('basic');
  const [spec, setSpec] = useState<DockerContainerSpec>(EMPTY_CONTAINER_SPEC);
  const [networks, setNetworks] = useState<DockerNetworkRow[]>([]);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [networkError, setNetworkError] = useState('');
  const [reloadTick, setReloadTick] = useState(0);
  const [networkAliasesText, setNetworkAliasesText] = useState('');
  const [dnsText, setDnsText] = useState('');
  const [extraHostsText, setExtraHostsText] = useState('');
  const [devicesText, setDevicesText] = useState('');
  const [networkEndpoints, setNetworkEndpoints] = useState<Record<string, DockerNetworkEndpointValues>>(() => emptyNetworkEndpointMap());
  const [originalAutoRemove, setOriginalAutoRemove] = useState(false);

  const syncMultilineText = (next: DockerContainerSpec) => {
    setNetworkAliasesText(next.networkAliases.join('\n'));
    setDnsText(next.dns.join('\n'));
    setExtraHostsText(next.extraHosts.join('\n'));
    setDevicesText(next.devices.join('\n'));
  };

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setTab('basic');
    const initialSpec = editId || !initialImage ? EMPTY_CONTAINER_SPEC : { ...EMPTY_CONTAINER_SPEC, image: initialImage };
    setSpec(initialSpec);
    syncMultilineText(initialSpec);
    setNetworks([]);
    setNetworkEndpoints(emptyNetworkEndpointMap());
    setOriginalAutoRemove(false);
    setLoadError('');
    setNetworkError('');
    const load = async () => {
      setLoading(true);
      try {
        const networkPayload = await listDockerResources(sessionId, 'networks');
        if (cancelled) return;
        if (networkPayload.success) {
          setNetworks((networkPayload.items || []) as DockerNetworkRow[]);
        } else {
          setNetworkError(dockerPayloadMessage(networkPayload));
        }
        if (!editId) return;
        const payload = await inspectDockerResource(sessionId, 'containers', editId);
        if (cancelled) return;
        if (!payload.success || !payload.item) {
          const message = dockerPayloadMessage(payload);
          setLoadError(message);
          await alertDockerError(message);
          return;
        }
        try {
          const state = formStateFromInspect(payload.item);
          setSpec(state.spec);
          syncMultilineText(state.spec);
          setNetworkEndpoints(state.endpoints);
          setOriginalAutoRemove(state.autoRemove);
        } catch (error) {
          const message = error instanceof Error ? error.message : String(error);
          setLoadError(message);
          await alertDockerError(message);
        }
      } finally {
        if (!cancelled) setLoading(false);
      }
    };
    void load();
    return () => {
      cancelled = true;
    };
  }, [open, editId, initialImage, sessionId, reloadTick]);

  const update = (patch: Partial<DockerContainerSpec>) => setSpec((current) => ({ ...current, ...patch }));

  const handleSave = async () => {
    if (editId && loadError) {
      await alertDockerError(loadError);
      return;
    }
    if (!spec.image.trim()) {
      await alertDockerError(t('镜像名称不能为空'));
      return;
    }
    if (editId && !(await confirmDockerAction(t('更新会删除并重建容器，继续吗？')))) {
      return;
    }
    setSaving(true);
    const cleanedSpec: DockerContainerSpec = {
      ...spec,
      ports: spec.ports.filter((row) => row.Container.trim()),
      volumes: spec.volumes.filter((row) => row.Host.trim() && row.Container.trim()),
      env: spec.env.filter((row) => row.Key.trim()),
      labels: spec.labels.filter((row) => row.Key.trim()),
      devices: spec.devices.filter((value) => value.trim()),
      ulimits: spec.ulimits.filter((row) => row.Name.trim()),
    };
    const payload = await runDockerOperation(sessionId, editId ? 'container.update' : 'container.create', {
      ...(editId ? { id: editId } : {}),
      spec: cleanedSpec,
    }, engine);
    setSaving(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    if (payload.message) {
      await alertDockerError(String(payload.message));
    }
    onSaved();
    onClose();
  };

  const handleClose = () => {
    if (saving) return;
    onClose();
  };

  const restartOptions = [
    { value: '', label: t('无') },
    { value: 'no', label: 'no' },
    { value: 'always', label: 'always' },
    { value: 'on-failure', label: 'on-failure' },
    { value: 'unless-stopped', label: 'unless-stopped' },
  ];
  const modeOptions = [
    { value: 'rw', label: t('读写') },
    { value: 'ro', label: t('只读') },
  ];
  const specialNetworkMode = spec.networkMode === 'host' || spec.networkMode === 'none' || spec.networkMode.startsWith('container:');
  const staticIpDisabled = !spec.network || specialNetworkMode || spec.network === 'bridge';
  const sharedNetworkMode = spec.networkMode.startsWith('container:');
  const switchNetwork = (value: string) => {
    if (value === spec.network) return;
    const nextEndpoints = cloneNetworkEndpointMap(networkEndpoints);
    if (spec.network && !specialNetworkMode) {
      nextEndpoints[spec.network] = {
        staticIP: spec.staticIP,
        staticIPv6: spec.staticIPv6,
        networkAliases: spec.networkAliases,
      };
    }
    const next = value ? networkEndpointFor(nextEndpoints, value) : emptyNetworkEndpoint();
    setNetworkEndpoints(nextEndpoints);
    update({
      network: value,
      networkMode: value || 'default',
      staticIP: next.staticIP,
      staticIPv6: next.staticIPv6,
      networkAliases: next.networkAliases,
    });
    setNetworkAliasesText(next.networkAliases.join('\n'));
  };

  const networkOptionValues = new Set(networks.map((row) => String(row.Name || '')).filter(Boolean));
  const networkOptions = [
    { value: '', label: t('默认') },
    ...(spec.network && !networkOptionValues.has(spec.network)
      ? [{ value: spec.network, label: spec.network }]
      : []),
    ...networks.map((row) => ({ value: String(row.Name || ''), label: String(row.Name || '') })),
  ];

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={editId ? t('编辑容器') : t('创建容器')}
      size="lg"
      bodyClassName="docker-form-body"
      footer={(
        <>
          <Button size="sm" onClick={handleClose} disabled={saving}>{t('取消')}</Button>
          <Button size="sm" variant="primary" onClick={() => void handleSave()} disabled={saving || loading || Boolean(editId && loadError)}>{t('保存')}</Button>
        </>
      )}
    >
      <div className="docker-form-tabs">
        {[
          ['basic', t('基础')],
          ['network', t('网络')],
          ['ports', t('端口')],
          ['mounts', t('挂载')],
          ['advanced', t('高级')],
        ].map(([value, label]) => (
          <button key={value} type="button" className={`docker-form-tab${tab === value ? ' active' : ''}`} onClick={() => setTab(value)}>{label}</button>
        ))}
      </div>
      {loading ? <div className="docker-state">{t('加载中...')}</div> : null}
      {!loading && loadError ? (
        <div className="docker-state docker-state-error">
          <div className="docker-error-text">{loadError}</div>
          <Button size="sm" onClick={() => setReloadTick((value) => value + 1)}>{t('刷新')}</Button>
        </div>
      ) : null}
      {!loading && networkError ? <div className="docker-hint">{t('加载失败')}: {networkError}</div> : null}
      {!loading && tab === 'basic' ? (
        <>
          <label className="docker-field">
            <span>{t('容器名称')}</span>
            <input id="docker-container-name" className="docker-input" value={spec.name} placeholder={t('留空由 Docker 自动生成')} onChange={(event) => update({ name: event.target.value })} />
          </label>
          <label className="docker-field">
            <span>{t('镜像')}</span>
            <input id="docker-container-image" className="docker-input" value={spec.image} placeholder="nginx:latest" onChange={(event) => update({ image: event.target.value })} />
          </label>
          <label className="docker-field">
            <span>{t('命令')}</span>
            <input id="docker-container-command" className="docker-input" value={spec.command} onChange={(event) => update({ command: event.target.value })} />
          </label>
          <label className="docker-field">
            <span>{t('重启策略')}</span>
            <Select value={spec.restartPolicy} onChange={(value) => update({ restartPolicy: value })} options={restartOptions} aria-label={t('重启策略')} />
          </label>
          <div className="docker-switch-grid">
            <label className="docker-switch-row"><Switch size="sm" checked={spec.tty} onChange={() => update({ tty: !spec.tty })} aria-label="TTY" /><span>TTY (-t)</span></label>
            <label className="docker-switch-row"><Switch size="sm" checked={spec.openStdin} onChange={() => update({ openStdin: !spec.openStdin })} aria-label="STDIN" /><span>STDIN (-i)</span></label>
            <label className="docker-switch-row"><Switch size="sm" checked={spec.autoRemove} disabled={Boolean(editId && originalAutoRemove)} onChange={() => update({ autoRemove: !spec.autoRemove })} aria-label={t('自动删除')} /><span>{t('自动删除')}</span></label>
            <label className="docker-switch-row"><Switch size="sm" checked={spec.privileged} onChange={() => update({ privileged: !spec.privileged })} aria-label={t('特权模式')} /><span>{t('特权模式')}</span></label>
            <label className="docker-switch-row"><Switch size="sm" checked={spec.init} onChange={() => update({ init: !spec.init })} aria-label="Init" /><span>Init</span></label>
            <label className="docker-switch-row"><Switch size="sm" checked={spec.readOnlyRootfs} onChange={() => update({ readOnlyRootfs: !spec.readOnlyRootfs })} aria-label={t('只读')} /><span>{t('只读根文件系统')}</span></label>
          </div>
        </>
      ) : null}
      {!loading && tab === 'network' ? (
        <>
          <label className="docker-field">
            <span>{t('网络')}</span>
            <Select
              value={spec.network}
              onChange={switchNetwork}
              options={networkOptions}
              aria-label={t('网络')}
            />
          </label>
          {specialNetworkMode ? (
            <p className="docker-hint">Network mode: {spec.networkMode}</p>
          ) : null}
          <div className="docker-grid-2">
            <label className="docker-field">
              <span>{t('静态 IP')}</span>
              <input className="docker-input" disabled={staticIpDisabled} value={spec.staticIP} onChange={(event) => update({ staticIP: event.target.value })} />
            </label>
            <label className="docker-field">
              <span>{t('静态 IP')} (IPv6)</span>
              <input className="docker-input" disabled={staticIpDisabled} value={spec.staticIPv6} onChange={(event) => update({ staticIPv6: event.target.value })} />
            </label>
          </div>
          <div className="docker-grid-2">
            <label className="docker-field">
              <span>{t('主机名')}</span>
              <input className="docker-input" disabled={sharedNetworkMode} value={spec.hostname} onChange={(event) => update({ hostname: event.target.value })} />
            </label>
          </div>
          <label className="docker-field">
            <span>{t('网络别名')}</span>
            <textarea
              className="docker-input docker-textarea-sm"
              value={networkAliasesText}
              onChange={(event) => {
                const value = event.target.value;
                setNetworkAliasesText(value);
                update({ networkAliases: value.split('\n').map((item) => item.trim()).filter(Boolean) });
              }}
            />
          </label>
          <label className="docker-field">
            <span>{t('DNS')}</span>
            <textarea
              className="docker-input docker-textarea-sm"
              value={dnsText}
              onChange={(event) => {
                const value = event.target.value;
                setDnsText(value);
                update({ dns: value.split('\n').map((item) => item.trim()).filter(Boolean) });
              }}
            />
          </label>
          <label className="docker-field">
            <span>{t('额外主机')}</span>
            <textarea
              className="docker-input docker-textarea-sm"
              value={extraHostsText}
              onChange={(event) => {
                const value = event.target.value;
                setExtraHostsText(value);
                update({ extraHosts: value.split('\n').map((item) => item.trim()).filter(Boolean) });
              }}
            />
          </label>
        </>
      ) : null}
      {!loading && tab === 'ports' ? (
        <div className="docker-field">
          <span>{t('端口映射')}</span>
          {spec.ports.map((row, index) => (
            <div className="docker-row" key={index}>
              <input className="docker-input" placeholder="Host IP" value={row.HostIP} onChange={(event) => update({ ports: spec.ports.map((item, itemIndex) => itemIndex === index ? { ...item, HostIP: event.target.value } : item) })} />
              <input className="docker-input" placeholder={t('宿主端口')} value={row.Host} onChange={(event) => update({ ports: spec.ports.map((item, itemIndex) => itemIndex === index ? { ...item, Host: event.target.value } : item) })} />
              <input className="docker-input" placeholder={t('容器端口')} value={row.Container} onChange={(event) => update({ ports: spec.ports.map((item, itemIndex) => itemIndex === index ? { ...item, Container: event.target.value } : item) })} />
              <Select width={88} value={row.Protocol} onChange={(value) => update({ ports: spec.ports.map((item, itemIndex) => itemIndex === index ? { ...item, Protocol: value } : item) })} options={PROTOCOL_OPTIONS} aria-label={t('协议')} />
              <Button size="icon" variant="ghost" aria-label={t('删除')} onClick={() => update({ ports: spec.ports.filter((_, itemIndex) => itemIndex !== index) })}><Trash2 size={13} /></Button>
            </div>
          ))}
          <Button size="sm" variant="ghost" onClick={() => update({ ports: [...spec.ports, { Host: '', Container: '', Protocol: 'tcp', HostIP: '' }] })}><Plus size={13} /> {t('添加')}</Button>
        </div>
      ) : null}
      {!loading && tab === 'mounts' ? (
        <div className="docker-field">
          <span>{t('挂载')}</span>
          {spec.volumes.map((row, index) => (
            <div className="docker-row" key={index}>
              <input className="docker-input" placeholder={t('主机路径/卷')} value={row.Host} onChange={(event) => update({ volumes: spec.volumes.map((item, itemIndex) => itemIndex === index ? { ...item, Host: event.target.value } : item) })} />
              <input className="docker-input" placeholder={t('容器路径')} value={row.Container} onChange={(event) => update({ volumes: spec.volumes.map((item, itemIndex) => itemIndex === index ? { ...item, Container: event.target.value } : item) })} />
              <Select width={88} value={row.Mode} onChange={(value) => update({ volumes: spec.volumes.map((item, itemIndex) => itemIndex === index ? { ...item, Mode: value } : item) })} options={modeOptions} aria-label={t('读写')} />
              <Button size="icon" variant="ghost" aria-label={t('删除')} onClick={() => update({ volumes: spec.volumes.filter((_, itemIndex) => itemIndex !== index) })}><Trash2 size={13} /></Button>
            </div>
          ))}
          <Button size="sm" variant="ghost" onClick={() => update({ volumes: [...spec.volumes, { Host: '', Container: '', Mode: 'rw' }] })}><Plus size={13} /> {t('添加')}</Button>
        </div>
      ) : null}
      {!loading && tab === 'advanced' ? (
        <>
          <div className="docker-field">
            <span>{t('环境变量')}</span>
            <DockerKeyValueEditor items={spec.env} onChange={(env) => update({ env })} />
          </div>
          <div className="docker-field">
            <span>{t('标签')}</span>
            <DockerKeyValueEditor items={spec.labels} onChange={(labels) => update({ labels })} />
          </div>
          <label className="docker-field">
            <span>{t('设备')}</span>
            <textarea
              className="docker-input docker-textarea-sm"
              value={devicesText}
              placeholder="/dev/fuse:/dev/fuse:rwm"
              onChange={(event) => {
                const value = event.target.value;
                setDevicesText(value);
                update({ devices: value.split('\n').map((item) => item.trim()).filter(Boolean) });
              }}
            />
          </label>
          <div className="docker-field">
            <span>Ulimit</span>
            {spec.ulimits.map((row, index) => (
              <div className="docker-row" key={index}>
                <input className="docker-input" placeholder={t('名称')} value={row.Name} onChange={(event) => update({ ulimits: spec.ulimits.map((item, itemIndex) => itemIndex === index ? { ...item, Name: event.target.value } : item) })} />
                <input className="docker-input" placeholder="Soft" value={row.Soft} onChange={(event) => update({ ulimits: spec.ulimits.map((item, itemIndex) => itemIndex === index ? { ...item, Soft: event.target.value } : item) })} />
                <input className="docker-input" placeholder="Hard" value={row.Hard} onChange={(event) => update({ ulimits: spec.ulimits.map((item, itemIndex) => itemIndex === index ? { ...item, Hard: event.target.value } : item) })} />
                <Button size="icon" variant="ghost" aria-label={t('删除')} onClick={() => update({ ulimits: spec.ulimits.filter((_, itemIndex) => itemIndex !== index) })}><Trash2 size={13} /></Button>
              </div>
            ))}
            <Button size="sm" variant="ghost" onClick={() => update({ ulimits: [...spec.ulimits, { Name: '', Soft: '', Hard: '' }] })}><Plus size={13} /> {t('添加')}</Button>
          </div>
        </>
      ) : null}
    </Modal>
  );
}
