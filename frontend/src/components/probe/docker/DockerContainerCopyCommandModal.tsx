import { useEffect, useState } from 'react';
import { t } from '../../../i18n.ts';
import { writeClipboardText } from '../../../utils/terminalHelpers.ts';
import { Button, Modal, Select } from '../../ui';
import { alertDockerError } from './dockerDialog.ts';
import { dockerExecCommand, dockerExecMenuLabel, type DockerEngineKind } from './dockerEngine.ts';

const SHELL_OPTIONS = ['/bin/sh', '/bin/ash', '/bin/bash'];

export default function DockerContainerCopyCommandModal({
  open,
  containerId,
  containerName,
  engine = 'docker',
  onClose,
  addToast,
}: {
  open: boolean;
  containerId: string;
  containerName: string;
  engine?: DockerEngineKind;
  onClose: () => void;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}) {
  const [choice, setChoice] = useState('/bin/sh');
  const [customShell, setCustomShell] = useState('');
  const [copyFailed, setCopyFailed] = useState(false);

  useEffect(() => {
    if (!open) return;
    setChoice('/bin/sh');
    setCustomShell('');
    setCopyFailed(false);
  }, [open, containerId]);

  const shell = choice === 'custom' ? customShell.trim() : choice;

  const handleCopy = async () => {
    if (!shell) {
      await alertDockerError(t('请输入 Shell 路径'));
      return;
    }
    try {
      await writeClipboardText(dockerExecCommand(engine, containerId, shell));
      addToast(t('已复制'), 'success', 2000);
      onClose();
    } catch {
      setCopyFailed(true);
      addToast(t('复制失败'), 'error', 3000);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`${dockerExecMenuLabel(t('复制 docker exec 命令'), engine)} ${containerName}`}
      size="sm"
      footer={(
        <>
          <Button size="sm" onClick={onClose}>{t('取消')}</Button>
          <Button size="sm" variant="primary" onClick={() => void handleCopy()}>
            {copyFailed ? t('复制失败') : t('复制')}
          </Button>
        </>
      )}
    >
      <label className="docker-field">
        <span>Shell</span>
        <Select
          value={choice}
          onChange={setChoice}
          options={[...SHELL_OPTIONS.map((value) => ({ value, label: value })), { value: 'custom', label: t('自定义') }]}
          aria-label="Shell"
        />
      </label>
      {choice === 'custom' ? (
        <label className="docker-field">
          <span>{t('自定义')}</span>
          <input id="docker-container-copy-shell" className="docker-input" value={customShell} placeholder="/bin/sh" onChange={(event) => setCustomShell(event.target.value)} />
        </label>
      ) : null}
      <p className="docker-hint">{dockerExecCommand(engine, containerId, shell)}</p>
    </Modal>
  );
}
