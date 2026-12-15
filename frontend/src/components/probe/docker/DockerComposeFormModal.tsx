import { FileUp, FolderOpen } from 'lucide-react';
import { useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError } from './dockerDialog.ts';
import DockerPathPickerModal from './DockerPathPickerModal.tsx';
import { runDockerOperation } from './dockerApi.ts';
import { dockerPayloadMessage, type DockerPayload } from './dockerTypes.ts';

const DEFAULT_COMPOSE = 'services:\n  app:\n    image: nginx:latest\n    restart: unless-stopped\n    ports:\n      - "8080:80"\n';

export default function DockerComposeFormModal({
  sessionId,
  open,
  existingNames = [],
  onClose,
  onCreated,
}: {
  sessionId: string;
  open: boolean;
  existingNames?: string[];
  onClose: () => void;
  onCreated: () => void;
}) {
  const [name, setName] = useState('');
  const [dir, setDir] = useState('');
  const [dirPickerOpen, setDirPickerOpen] = useState(false);
  const [source, setSource] = useState<'create' | 'upload'>('create');
  const [content, setContent] = useState(DEFAULT_COMPOSE);
  const [startAfter, setStartAfter] = useState(false);
  const [busy, setBusy] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  const reset = () => {
    setName('');
    setDir('');
    setSource('create');
    setContent(DEFAULT_COMPOSE);
    setStartAfter(false);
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
    if (existingNames.includes(name.trim())) {
      await alertDockerError(t('项目已存在，请换一个名称'));
      return;
    }
    if (!content.trim()) {
      await alertDockerError(t('compose 文件内容不能为空'));
      return;
    }
    setBusy(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, 'compose.save', { name: name.trim(), dir: dir.trim(), content, envs: [], createOnly: true });
    if (!payload.success) {
      setBusy(false);
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    if (payload.message) {
      await alertDockerError(String(payload.message));
    }
    if (startAfter) {
      const upPayload = await runDockerOperation(sessionId, 'compose.up', { name: name.trim(), dir: dir.trim(), forcePull: false });
      if (!upPayload.success) {
        // 项目文件已保存，关闭表单让用户从卡片重试启动，避免被“项目已存在”拦住。
        setBusy(false);
        reset();
        onCreated();
        onClose();
        await alertDockerError(dockerPayloadMessage(upPayload));
        return;
      }
    }
    setBusy(false);
    reset();
    onCreated();
    onClose();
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
