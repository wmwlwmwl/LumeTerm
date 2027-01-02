import { Check, GitBranch, Search, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, EmptyState, Modal } from '../../ui';
import Tiptop from '../../Tiptop.tsx';

export default function GitBranchPickerModal({
  open,
  branches,
  currentBranch,
  busy,
  onClose,
  onSwitch,
  onDelete,
}: {
  open: boolean;
  repoPath: string;
  branches: string[];
  currentBranch: string;
  busy: boolean;
  onClose: () => void;
  onSwitch: (branch: string) => void;
  onDelete: (branch: string) => void;
}) {
  const [filter, setFilter] = useState('');
  useEffect(() => {
    if (open) {
      setFilter('');
    }
  }, [open]);
  const normalizedFilter = filter.trim().toLowerCase();
  const visibleBranches = useMemo(
    () => branches.filter((branch) => !normalizedFilter || branch.toLowerCase().includes(normalizedFilter)),
    [branches, normalizedFilter],
  );
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t('切换分支')}
      icon={<GitBranch size={16} />}
      size="sm"
      footer={<Button size="sm" onClick={onClose}>{t('取消')}</Button>}
    >
      <div className="flex min-w-0 flex-col gap-2">
        <div className="relative flex items-center">
          <Search size={13} className="pointer-events-none absolute left-2 text-tertiary" />
          <input
            className="h-8 w-full rounded-[var(--radius-xs)] border border-line bg-sunken pl-7 pr-2 text-xs text-primary outline-none focus:border-accent-border"
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
            placeholder={t('搜索')}
            aria-label={t('搜索')}
          />
        </div>
        <div className="flex max-h-[320px] min-h-[120px] flex-col gap-0.5 overflow-auto">
          {visibleBranches.length === 0 ? (
            <EmptyState className="flex-1 justify-center" icon={<GitBranch size={22} />} text={t('无内容')} />
          ) : visibleBranches.map((branch) => {
            const current = branch === currentBranch;
            return (
              <div key={branch} className={`flex min-h-8 min-w-0 items-center gap-1 rounded-[var(--radius-xs)] ${current ? 'text-accent' : 'text-primary hover:bg-hover'}`}>
                <button
                  type="button"
                  className="flex min-h-8 min-w-0 flex-1 items-center gap-2 px-2 text-left text-xs disabled:cursor-not-allowed"
                  disabled={busy || current}
                  onClick={() => onSwitch(branch)}
                >
                  <GitBranch size={13} className="shrink-0" />
                  <span className="min-w-0 flex-1 truncate">{branch}</span>
                  {current ? <Check size={13} className="shrink-0" /> : null}
                </button>
                {!current ? (
                  <Tiptop text={t('删除分支')}>
                    <button
                      type="button"
                      aria-label={t('删除分支')}
                      className="mr-1 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[var(--radius-xs)] text-danger hover:bg-hover disabled:cursor-not-allowed disabled:opacity-45"
                      disabled={busy}
                      onClick={() => onDelete(branch)}
                    >
                      <Trash2 size={13} />
                    </button>
                  </Tiptop>
                ) : null}
              </div>
            );
          })}
        </div>
      </div>
    </Modal>
  );
}
