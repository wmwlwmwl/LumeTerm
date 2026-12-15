import { ChevronUp, Folder, RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, EmptyState, Modal } from '../../ui';
import { browseDockerPath } from './dockerApi.ts';
import { dockerPayloadMessage } from './dockerTypes.ts';

interface DockerPathEntry {
  Name: string;
  IsDir?: boolean;
}

function parentDockerPath(value: string): string {
  const trimmed = value.replace(/\/+$/, '');
  if (!trimmed) return '/';
  if (trimmed === '~' || trimmed === '$HOME') return '~';
  if (trimmed === '/') return '/';
  const index = trimmed.lastIndexOf('/');
  if (index < 0) return '~';
  if (index === 0) return '/';
  const parent = trimmed.slice(0, index);
  return parent === '$HOME' ? '~' : parent;
}

export default function DockerPathPickerModal({
  sessionId,
  open,
  initialPath,
  onClose,
  onSelect,
}: {
  sessionId: string;
  open: boolean;
  initialPath?: string;
  onClose: () => void;
  onSelect: (path: string) => void;
}) {
  const [current, setCurrent] = useState('~');
  const [input, setInput] = useState('~');
  const [entries, setEntries] = useState<DockerPathEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  // 连续点击目录/刷新时只允许最后一次请求写回，避免旧目录覆盖新目录。
  const requestSeqRef = useRef(0);

  const load = useCallback(async (target: string) => {
    const seq = ++requestSeqRef.current;
    setLoading(true);
    setError('');
    const payload = await browseDockerPath(sessionId, target);
    if (seq !== requestSeqRef.current) return;
    setLoading(false);
    if (!payload.success) {
      setError(dockerPayloadMessage(payload));
      setEntries([]);
      return;
    }
    setCurrent(target);
    setInput(target);
    setEntries((payload.items || []) as DockerPathEntry[]);
  }, [sessionId]);

  useEffect(() => {
    if (!open) {
      requestSeqRef.current += 1;
      return;
    }
    void load(initialPath || '~');
  }, [open, initialPath, load]);

  const joinPath = (name: string) => (current === '/' ? `/${name}` : `${current.replace(/\/+$/, '')}/${name}`);
  const selectedPath = input.trim() || current;

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t('选择目录')}
      size="md"
      footer={(
        <>
          <Button size="sm" onClick={onClose}>{t('取消')}</Button>
          <Button
            size="sm"
            variant="primary"
            onClick={() => {
              onSelect(selectedPath);
              onClose();
            }}
          >
            {t('选择此目录')}
          </Button>
        </>
      )}
    >
      <div className="docker-path-toolbar">
        <Button size="sm" variant="ghost" title={t('上一级')} aria-label={t('上一级')} disabled={current === '/' || current === '~' || current === '$HOME'} onClick={() => void load(parentDockerPath(current))}>
          <ChevronUp size={13} />
        </Button>
        <input
          className="docker-input"
          value={input}
          aria-label={t('目录')}
          onChange={(event) => setInput(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Enter') {
              event.preventDefault();
              void load(input.trim() || '~');
            }
          }}
        />
        <Button size="sm" variant="ghost" title={t('刷新')} aria-label={t('刷新')} onClick={() => void load(input.trim() || '~')}>
          <RefreshCw size={13} />
        </Button>
      </div>
      {error ? (
        <div className="docker-state docker-state-error">
          <div className="docker-error-text">{error}</div>
        </div>
      ) : loading ? (
        <div className="docker-state">{t('加载中...')}</div>
      ) : (
        <div className="docker-path-list">
          {entries.length === 0 ? (
            <EmptyState className="flex-1 justify-center" icon={<Folder size={22} />} text={t('没有子目录')} />
          ) : entries.map((entry) => (
            <button
              key={entry.Name}
              type="button"
              className="docker-path-item"
              onClick={() => void load(joinPath(entry.Name))}
            >
              <Folder size={14} />
              <span>{entry.Name}</span>
            </button>
          ))}
        </div>
      )}
    </Modal>
  );
}
