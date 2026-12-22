import { FileUp, FolderOpen } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError } from './dockerDialog.ts';
import DockerPathPickerModal from './DockerPathPickerModal.tsx';
import { runDockerOperation } from './dockerApi.ts';
import {
  beginDockerComposeAction,
  clearPendingDockerComposeRecord,
  latestPendingDockerComposeRecord,
  markDockerComposeChanged,
  savePendingDockerComposeRecord,
  type PendingDockerComposeRecord,
} from './dockerComposeActions.ts';
import { dockerComposeCreatedConfigFile, type DockerEngineKind } from './dockerEngine.ts';
import { dockerPayloadMessage, type DockerPayload } from './dockerTypes.ts';

const DEFAULT_COMPOSE = 'services:\n  app:\n    image: nginx:latest\n    restart: unless-stopped\n    ports:\n      - "8080:80"\n';

export default function DockerComposeFormModal({
  sessionId,
  sessionKey,
  engine = 'docker',
  open,
  existingNames = [],
  onClose,
}: {
  sessionId: string;
  /** 稳定会话 id：根终端关闭后 sessionId 会换成其它存活终端，待补登记快照仍按它存取。 */
  sessionKey?: string;
  engine?: DockerEngineKind;
  open: boolean;
  existingNames?: string[];
  onClose: () => void;
}) {
  // 接口调用必须用仍存活的终端 id；待补登记快照属于整条会话，用稳定会话 id 存取，
  // 否则根终端关闭后 liveTerminalId 变化会让新表单找不到之前保存的快照。
  const recordScopeId = sessionKey || sessionId;
  const [name, setName] = useState('');
  const [dir, setDir] = useState('');
  const [dirPickerOpen, setDirPickerOpen] = useState(false);
  const [source, setSource] = useState<'create' | 'upload'>('create');
  const [content, setContent] = useState(DEFAULT_COMPOSE);
  const [startAfter, setStartAfter] = useState(false);
  const [busy, setBusy] = useState(false);
  // 后端已写入文件但位置登记失败：保存当时的草稿快照。只有名称、目录、内容都未改变时，
  // 下一次确认才只补登记，不重写文件、不启动项目；改动后创建别的项目不会误用补登记。
  const [pendingRecord, setPendingRecord] = useState<PendingDockerComposeRecord | null>(null);
  const fileRef = useRef<HTMLInputElement>(null);

  // 切换页签会卸载弹窗，关闭弹窗也会清空本地草稿；待补登记快照保存在模块级存储中，
  // 再次打开同一会话的新建表单时恢复，避免已写入的自定义目录文件失去登记入口。
  useEffect(() => {
    if (!open) return;
    const pending = latestPendingDockerComposeRecord(recordScopeId);
    if (!pending) return;
    setName(pending.name);
    setDir(pending.dir);
    setContent(pending.content);
    setSource('create');
    setStartAfter(false);
    setPendingRecord(pending);
  }, [open, recordScopeId]);

  const reset = () => {
    setName('');
    setDir('');
    setSource('create');
    setContent(DEFAULT_COMPOSE);
    setStartAfter(false);
    setPendingRecord(null);
  };

  const handleClose = () => {
    if (busy) return;
    reset();
    onClose();
  };

  const handleUpload = async (file: File | undefined) => {
    if (!file) return;
    const text = await file.text();
    if (!text.trim()) {
      await alertDockerError(t('文件内容为空'));
      return;
    }
    setContent(text);
  };

  const handleSave = async () => {
    if (!name.trim()) {
      await alertDockerError(t('项目名称不能为空'));
      return;
    }
    if (!content.trim()) {
      await alertDockerError(t('compose 文件内容不能为空'));
      return;
    }
    const projectName = name.trim();
    const pending = pendingRecord !== null
      && pendingRecord.name === projectName
      && pendingRecord.dir === dir.trim()
      && pendingRecord.content === content;
    // 位置登记重试面对的是刚新建的项目；刷新列表后它可能已经作为托管卡片出现，
    // 不能因此把“补登记”误判成同名新建而拦住。
    if (!pending && existingNames.includes(projectName)) {
      await alertDockerError(t('项目已存在，请换一个名称'));
      return;
    }
    // 新建/启动可能耗时较长，且用户切走 Compose 子页签会卸载本弹窗。
    // 使用模块级项目 busy + revision，让返回后的新实例仍能刷新出项目真实状态。
    const releaseBusy = beginDockerComposeAction(sessionId, projectName);
    if (!releaseBusy) return;
    setBusy(true);
    try {
      if (pending) {
        const payload: DockerPayload = await runDockerOperation(sessionId, 'compose.save', {
          name: projectName,
          dir: dir.trim(),
          fileName: 'docker-compose.yml',
          registerOnly: true,
        }, engine);
        if (!payload.success) {
          // 文件在等待补登记期间被外部删掉：下一次确认重新走新建，不再尝试登记。
          if (payload.code === 'COMPOSE_FILE_MISSING') {
            clearPendingDockerComposeRecord(recordScopeId, projectName);
            setPendingRecord(null);
            markDockerComposeChanged(sessionId, projectName);
          }
          await alertDockerError(dockerPayloadMessage(payload));
          return;
        }
        clearPendingDockerComposeRecord(recordScopeId, projectName);
        setPendingRecord(null);
        markDockerComposeChanged(sessionId, projectName);
        if (payload.message) {
          await alertDockerError(String(payload.message));
        }
      } else {
        const payload: DockerPayload = await runDockerOperation(sessionId, 'compose.save', { name: projectName, dir: dir.trim(), content, envs: [], createOnly: true }, engine);
        if (!payload.success) {
          if (payload.fileSaved) {
            // 文件已经落盘：保留表单并切换到补登记重试；不把“文件已保存”当成完整成功，
            // 也不进入立即启动，直到位置记录可恢复后续固定使用这份配置。
            const pendingSnapshot = { name: projectName, dir: dir.trim(), content };
            setPendingRecord(pendingSnapshot);
            savePendingDockerComposeRecord(recordScopeId, pendingSnapshot);
            markDockerComposeChanged(sessionId, projectName);
          }
          await alertDockerError(dockerPayloadMessage(payload));
          return;
        }
        clearPendingDockerComposeRecord(recordScopeId, projectName);
        setPendingRecord(null);
        // 文件已写入就必须通知列表；即使当前实例已卸载，新挂载的 ComposeTab 也会重新拉取。
        markDockerComposeChanged(sessionId, projectName);
        if (payload.message) {
          await alertDockerError(String(payload.message));
        }
      }
      if (startAfter) {
        const upPayload = await runDockerOperation(sessionId, 'compose.up', {
          name: projectName,
          dir: dir.trim(),
          // 数组传输：路径本身可能含逗号，字符串会被后端按逗号拆成多个 -f。
          configFiles: [dockerComposeCreatedConfigFile(dir, name)],
          forcePull: false,
        }, engine);
        if (!upPayload.success) {
          // up 可能已启动部分服务后失败；保存时的 mark 发生在 up 之前，这里再通知一次。
          markDockerComposeChanged(sessionId, projectName);
          // 项目文件已保存，关闭表单让用户从卡片重试启动，避免被“项目已存在”拦住。
          reset();
          onClose();
          await alertDockerError(dockerPayloadMessage(upPayload));
          return;
        }
        markDockerComposeChanged(sessionId, projectName);
      }
      reset();
      onClose();
    } finally {
      setBusy(false);
      releaseBusy();
    }
  };

  const defaultDir = `~/.lumeterm/docker/compose/${name.trim() || '<name>'}`;
  const projectPath = `${dir.trim() || defaultDir}/docker-compose.yml`;

  return (
    <>
      <Modal
      open={open}
      onClose={handleClose}
      title={t('新建项目')}
      size="lg"
      footer={(
        <>
          <Button size="sm" onClick={handleClose} disabled={busy}>{t('取消')}</Button>
          <Button size="sm" variant="primary" onClick={() => void handleSave()} disabled={busy}>{t('确认')}</Button>
        </>
      )}
    >
      <label className="docker-field">
        <span>{t('项目名称')} *</span>
        <input id="docker-compose-name" className="docker-input" value={name} placeholder={t('请输入项目名称')} onChange={(event) => setName(event.target.value)} />
      </label>
      <div className="docker-field">
        <span>{t('目录')}</span>
        <div className="docker-path-input-row">
          <input
            id="docker-compose-dir"
            className="docker-input"
            aria-label={t('目录')}
            value={dir}
            placeholder={defaultDir}
            onChange={(event) => setDir(event.target.value)}
          />
          <Button size="sm" variant="secondary" onClick={() => setDirPickerOpen(true)}>
            <FolderOpen size={13} /> {t('浏览')}
          </Button>
        </div>
        <div className="docker-path-preview">
          <FolderOpen size={13} />
          <span>{projectPath}</span>
        </div>
      </div>
      <div className="docker-field">
        <span>{t('来源')}</span>
        <div className="docker-source-options">
          <label className="docker-radio">
            <input type="radio" name="docker-compose-source" checked={source === 'create'} onChange={() => setSource('create')} />
            {t('创建 docker-compose.yml')}
          </label>
          <label className="docker-radio">
            <input type="radio" name="docker-compose-source" checked={source === 'upload'} onChange={() => { setSource('upload'); fileRef.current?.click(); }} />
            {t('上传 docker-compose.yml')}
          </label>
        </div>
        <input
          ref={fileRef}
          type="file"
          accept=".yml,.yaml,text/yaml,text/plain"
          hidden
          onChange={(event) => { void handleUpload(event.target.files?.[0]); event.target.value = ''; }}
        />
        {source === 'upload' ? (
          <Button size="sm" variant="ghost" onClick={() => fileRef.current?.click()}>
            <FileUp size={13} /> {t('选择文件')}
          </Button>
        ) : null}
      </div>
      <div className="docker-field">
        <span>{t('docker-compose.yml')}</span>
        <textarea
          id="docker-compose-content"
          className="docker-input docker-textarea docker-compose-editor"
          aria-label="docker-compose.yml"
          spellCheck={false}
          value={content}
          onChange={(event) => setContent(event.target.value)}
        />
      </div>
      <label className="docker-checkbox">
        <input type="checkbox" checked={startAfter} onChange={(event) => setStartAfter(event.target.checked)} />
        {t('创建项目后立即启动')}
      </label>
    </Modal>
    <DockerPathPickerModal
      sessionId={sessionId}
      open={dirPickerOpen}
      initialPath={dir.trim() || '~'}
      onClose={() => setDirPickerOpen(false)}
      onSelect={setDir}
    />
    </>
  );
}
