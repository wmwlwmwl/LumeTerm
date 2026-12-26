import { useEffect, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal, Select } from '../../ui';
import { dockerExecCommand, type DockerEngineKind } from './dockerEngine.ts';

const SHELL_OPTIONS = ['/bin/sh', '/bin/ash', '/bin/bash'];

export default function DockerContainerTerminalModal({
  open,
  containerId,
  containerName,
  engine = 'docker',
  onOpen,
  onClose,
}: {
  open: boolean;
  containerId: string;
  containerName: string;
  engine?: DockerEngineKind;
  onOpen: (shell: string) => void;
  onClose: () => void;
}) {
  const [choice, setChoice] = useState('/bin/sh');
  const [customShell, setCustomShell] = useState('');

  useEffect(() => {
    if (!open) return;
    setChoice('/bin/sh');
    setCustomShell('');
  }, [open, containerId]);

  const shell = choice === 'custom' ? customShell.trim() : choice;

  const handleOpen = () => {
    if (!shell) {
      void window.lumeDialog?.alert(t('请输入 Shell 路径'), t('提示'));
      return;
    }
    onOpen(shell);
    onClose();
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`${t('容器内终端')} ${containerName}`}
      size="sm"
      footer={(
        <>
          <Button size="sm" onClick={onClose}>{t('取消')}</Button>
          <Button size="sm" variant="primary" onClick={handleOpen}>{t('打开终端')}</Button>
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
          <input id="docker-container-shell" className="docker-input" value={customShell} placeholder="/bin/sh" onChange={(event) => setCustomShell(event.target.value)} />
        </label>
      ) : null}
      <p className="docker-hint">{dockerExecCommand(engine, containerId, shell)}</p>
    </Modal>
  );
}
