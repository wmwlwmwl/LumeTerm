import { GitBranchPlus } from 'lucide-react';
import { useEffect, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';

export default function GitCreateBranchModal({
  open,
  branches,
  currentBranch,
  busy,
  onClose,
  onCreate,
}: {
  open: boolean;
  branches: string[];
  currentBranch: string;
  busy: boolean;
  onClose: () => void;
  onCreate: (branch: string) => void;
}) {
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  useEffect(() => {
    if (open) {
      setName('');
      setError('');
    }
  }, [open]);

  const submit = () => {
    const branch = name.trim();
    if (!branch || busy) {
      return;
    }
    if (branch.startsWith('-')) {
      setError(t('分支名不合法'));
      return;
    }
    if (branch === currentBranch || branches.includes(branch)) {
      setError(t('分支已存在'));
      return;
    }
    onCreate(branch);
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t('新建分支')}
      icon={<GitBranchPlus size={16} />}
      size="sm"
      footer={(
        <>
          <Button size="sm" onClick={onClose}>{t('取消')}</Button>
          <Button size="sm" variant="primary" disabled={busy || !name.trim()} onClick={submit}>{t('创建')}</Button>
        </>
      )}
    >
      <input
        id="git-create-branch-name"
        className="h-8 w-full rounded-[var(--radius-xs)] border border-line bg-sunken px-2 text-xs text-primary outline-none focus:border-accent-border"
        value={name}
        onChange={(event) => {
          setName(event.target.value);
          if (error) {
            setError('');
          }
        }}
        onKeyDown={(event) => {
          if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
            event.preventDefault();
            submit();
          }
        }}
        placeholder={t('输入分支名称')}
        aria-label={t('输入分支名称')}
      />
      {error ? <div className="mt-1.5 text-xs text-danger" role="alert">{error}</div> : null}
    </Modal>
  );
}
