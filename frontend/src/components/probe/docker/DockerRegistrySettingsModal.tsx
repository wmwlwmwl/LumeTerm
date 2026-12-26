import { RefreshCw, Save, ShieldAlert } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import type { DockerEngineKind } from './dockerEngine.ts';
import { dockerPayloadMessage, type DockerPayload } from './dockerTypes.ts';

type SettingsTab = 'mirrors' | 'proxy';

export default function DockerRegistrySettingsModal({
  sessionId,
  open,
  engine = 'docker',
  onClose,
  addToast,
}: {
  sessionId: string;
  open: boolean;
  engine?: DockerEngineKind;
  onClose: () => void;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}) {
  const [tab, setTab] = useState<SettingsTab>('mirrors');
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [mirrorsText, setMirrorsText] = useState('');
  const [mirrorsDirty, setMirrorsDirty] = useState(false);
  const [mirrorsKnown, setMirrorsKnown] = useState(true);
  const [proxyKnown, setProxyKnown] = useState(true);
  const [httpProxy, setHttpProxy] = useState('');
  const [httpsProxy, setHttpsProxy] = useState('');
  const [noProxy, setNoProxy] = useState('');
  const [proxyConfigFiles, setProxyConfigFiles] = useState<string[]>([]);
  // 逐项记录用户是否编辑过代理字段：读取失败时未编辑的空字段不能覆盖服务器配置。
  const [proxyDirty, setProxyDirty] = useState({ http: false, https: false, no: false });
  const [isRoot, setIsRoot] = useState(true);
  const [loaded, setLoaded] = useState(false);
  // 关闭/重开时旧读取请求晚到会覆盖用户正在编辑的字段，只允许最新一次写入。
  const loadSeqRef = useRef(0);

  const load = useCallback(async () => {
    if (!sessionId || engine === 'podman') return;
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setError('');
    setLoaded(false);
    const payload: DockerPayload = await runDockerOperation(sessionId, 'registry.info', {});
    if (seq !== loadSeqRef.current) return;
    setLoading(false);
    if (!payload.success) {
      setError(dockerPayloadMessage(payload));
      return;
    }
    setMirrorsText((payload.mirrors || []).join('\n'));
    setMirrorsDirty(false);
    setMirrorsKnown(payload.mirrorsKnown !== false);
    setProxyKnown(payload.proxyKnown !== false);
    setHttpProxy(String(payload.proxy?.HTTP_PROXY || ''));
    setHttpsProxy(String(payload.proxy?.HTTPS_PROXY || ''));
    setNoProxy(String(payload.proxy?.NO_PROXY || ''));
    setProxyDirty({ http: false, https: false, no: false });
    setProxyConfigFiles(payload.proxyConfigFiles || []);
    setIsRoot(payload.isRoot !== false);
    setLoaded(true);
  }, [sessionId, engine]);

  useEffect(() => {
    if (open) {
      if (engine === 'podman') {
        loadSeqRef.current += 1;
        setLoading(false);
        setSaving(false);
        setError('');
        setLoaded(false);
        setMirrorsDirty(false);
        setProxyDirty({ http: false, https: false, no: false });
      } else {
        void load();
      }
    } else {
      loadSeqRef.current += 1;
    }
  }, [open, engine, load]);

  const handleSave = async () => {
    if (engine === 'podman') return;
    const mirrorList = mirrorsText.split('\n').map((item) => item.trim()).filter(Boolean);
    const confirmed = await confirmDockerAction(t('保存后会重启 Docker 服务，正在运行的容器可能被重启或停止，继续吗？'));
    if (!confirmed) return;
    setSaving(true);
    const params: Record<string, unknown> = { restart: true };
    // 镜像源读不到时它是“未知”而非空列表：只改代理就不要把未知值当空值写回。
    if (mirrorsKnown || mirrorList.length > 0) {
      params.mirrors = mirrorList;
      if (!mirrorsKnown) {
        // 列表未知时不能把用户新增的几行当成完整列表覆盖服务器配置。
        params.mirrorsMerge = true;
      }
    }
    // 代理同理：读取失败且用户没编辑过任何字段时不提交，避免删掉服务器上已有的 drop-in；
    // 主动编辑（包括清空）则提交完整三项。
    // 无论是否读取成功，都只提交用户真正编辑过的字段；后端会读取现有
    // drop-in 并保留未编辑项，避免“只改镜像源却把代理清空”。
    if (proxyDirty.http) params.httpProxy = httpProxy.trim();
    if (proxyDirty.https) params.httpsProxy = httpsProxy.trim();
    if (proxyDirty.no) params.noProxy = noProxy.trim();
    const payload: DockerPayload = await runDockerOperation(sessionId, 'registry.save', params, engine);
    setSaving(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    addToast(payload.message ? String(payload.message) : t('Docker 配置已保存并重启'), 'success', 6000);
    setMirrorsDirty(false);
    setProxyDirty({ http: false, https: false, no: false });
    await load();
    onClose();
  };

  const handleClose = () => {
    if (saving) return;
    const dirty = mirrorsDirty || proxyDirty.http || proxyDirty.https || proxyDirty.no;
    if (dirty) {
      void confirmDockerAction(`${t('未保存的修改')} - ${t('放弃更改')}？`).then((confirmed) => {
        if (confirmed) onClose();
      });
      return;
    }
    onClose();
  };

  const handleRefresh = () => {
    const dirty = mirrorsDirty || proxyDirty.http || proxyDirty.https || proxyDirty.no;
    if (!dirty) {
      void load();
      return;
    }
    void confirmDockerAction(`${t('未保存的修改')} - ${t('放弃更改')}？`).then((confirmed) => {
      if (confirmed) void load();
    });
  };

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={engine === 'podman' ? t('Docker 设置').replace('Docker', 'Podman') : t('Docker 设置')}
      size="lg"
      footer={engine === 'podman' ? (
        <Button size="sm" variant="primary" onClick={onClose}>{t('关闭')}</Button>
      ) : (
        <>
          <Button size="sm" onClick={handleClose} disabled={saving}>{t('取消')}</Button>
          <Button size="sm" variant="primary" onClick={() => void handleSave()} disabled={saving || loading || !loaded}>
            <Save size={13} /> {t('保存并重启 Docker')}
          </Button>
        </>
      )}
    >
      {engine === 'podman' ? (
        <div className="docker-state">
          <div className="docker-error-text">
            {t('Podman 的镜像加速源与代理请在服务器上通过 registries.conf 与 containers.conf 配置，这里仅支持 Docker 守护进程。')}
          </div>
        </div>
      ) : (
        <>
      <div className="docker-form-tabs" role="tablist" aria-label={t('Docker 设置')}>
        <button type="button" role="tab" aria-selected={tab === 'mirrors'} className={`docker-form-tab${tab === 'mirrors' ? ' active' : ''}`} onClick={() => setTab('mirrors')}>
          {t('加速源设置')}
        </button>
        <button type="button" role="tab" aria-selected={tab === 'proxy'} className={`docker-form-tab${tab === 'proxy' ? ' active' : ''}`} onClick={() => setTab('proxy')}>
          {t('代理设置')}
        </button>
          <Button size="sm" variant="ghost" className="ml-auto" onClick={handleRefresh} disabled={loading || saving}>
          <RefreshCw size={13} className={loading ? 'spin' : undefined} /> {t('刷新')}
        </Button>
      </div>
      {error ? <div className="docker-state docker-state-error"><div className="docker-error-text">{error}</div></div> : null}
      {!isRoot ? (
        <div className="docker-permission-hint">
          <ShieldAlert size={14} />
          {t('当前不是 root，保存需要免密 sudo 权限')}
        </div>
      ) : null}
      {tab === 'mirrors' ? (
        <>
          <label className="docker-field">
            <span>{t('加速源（每行一个，已读取服务器当前配置）')}</span>
            <textarea
              id="docker-registry-mirrors"
              className="docker-input docker-textarea docker-env-editor"
              spellCheck={false}
              value={mirrorsText}
              disabled={saving || loading}
              placeholder="https://mirror.example.com"
              onChange={(event) => { setMirrorsText(event.target.value); setMirrorsDirty(true); }}
            />
          </label>
          <p className="docker-hint">
            {t('加速源写入 /etc/docker/daemon.json 的 registry-mirrors，保存后重启 Docker 生效。')}
          </p>
          {!mirrorsKnown ? <p className="docker-hint">{t('加载失败')}</p> : null}
        </>
      ) : (
        <>
          <label className="docker-field">
            <span>HTTP_PROXY</span>
            <input id="docker-proxy-http" className="docker-input" value={httpProxy} disabled={saving || loading} placeholder="http://192.168.1.10:7890" onChange={(event) => { setHttpProxy(event.target.value); setProxyDirty((value) => ({ ...value, http: true })); }} />
          </label>
          <label className="docker-field">
            <span>HTTPS_PROXY</span>
            <input id="docker-proxy-https" className="docker-input" value={httpsProxy} disabled={saving || loading} placeholder="http://192.168.1.10:7890" onChange={(event) => { setHttpsProxy(event.target.value); setProxyDirty((value) => ({ ...value, https: true })); }} />
          </label>
          <label className="docker-field">
            <span>NO_PROXY</span>
            <input id="docker-proxy-no" className="docker-input" value={noProxy} disabled={saving || loading} placeholder="localhost,127.0.0.1,192.168.0.0/16" onChange={(event) => { setNoProxy(event.target.value); setProxyDirty((value) => ({ ...value, no: true })); }} />
          </label>
          <p className="docker-hint">
            {t('以上为服务器上正在运行的 Docker 实际生效的代理环境变量（自动读取，不需要重新配置）。')}
          </p>
          {!proxyKnown ? <p className="docker-hint">{t('加载失败')}</p> : null}
          <p className="docker-hint">
            {t('代理写入 docker.service 的专用 drop-in：{path}。systemd 按文件名顺序加载 drop-in，同名变量以靠后的文件为准；若你的配置文件排序在 zz- 之后，可能覆盖本应用的设置。', {
              path: '/etc/systemd/system/docker.service.d/zz-lumeterm-proxy.conf',
            })}
          </p>
          {proxyConfigFiles.length > 0 ? (
            <p className="docker-hint">
              {t('检测到其他配置文件也设置了代理：{files}', { files: proxyConfigFiles.join(', ') })}
            </p>
          ) : null}
          <p className="docker-hint">
            {t('清空并保存只会移除本应用写入的 drop-in，其他文件里的旧配置会重新生效。')}
          </p>
        </>
      )}
        </>
      )}
    </Modal>
  );
}
