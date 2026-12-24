import { ChevronLeft, ChevronRight, Cloud, Download, RefreshCw, Search, Star } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError } from './dockerDialog.ts';
import { listPopularDockerHub, runDockerOperation, searchDockerHub } from './dockerApi.ts';
import DockerLogo from './DockerLogo.tsx';
import { dockerHubPullReference, type DockerEngineKind } from './dockerEngine.ts';
import { useDockerOperationPending } from './dockerOperationState.ts';
import { dockerPayloadMessage, type DockerPayload } from './dockerTypes.ts';

interface RegistryItem {
  name: string;
  fullName: string;
  description: string;
  stars: number;
  pulls: number;
  official: boolean;
}

// 空搜索时只给关键词建议，不展示任何编造的数据。
const SUGGESTIONS = ['nginx', 'redis', 'postgres', 'mysql', 'mongo', 'alpine', 'ubuntu', 'node', 'python', 'golang'];

interface RegistryCacheState {
  query: string;
  submitted: string;
  page: number;
  pageSize: number;
  count: number;
  items: RegistryItem[];
  error: string;
}

// 模块级缓存：切到首页或其他服务器（组件重新挂载）后仍保留上次搜索结果。
let registryCache: RegistryCacheState | null = null;

function formatCount(value: number): string {
  if (value >= 1000000000) return `${(value / 1000000000).toFixed(1)}B+`;
  if (value >= 1000000) return `${(value / 1000000).toFixed(1)}M+`;
  if (value >= 1000) return `${(value / 1000).toFixed(1)}K+`;
  return String(value);
}

export default function DockerRegistryTab({
  sessionId,
  engine = 'docker',
  addToast,
}: {
  sessionId: string;
  engine?: DockerEngineKind;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}) {
  const [query, setQuery] = useState(() => registryCache?.query ?? '');
  const [submitted, setSubmitted] = useState(() => registryCache?.submitted ?? '');
  const [page, setPage] = useState(() => registryCache?.page ?? 1);
  const [pageSize, setPageSize] = useState(() => registryCache?.pageSize ?? 0);
  const [count, setCount] = useState(() => registryCache?.count ?? 0);
  const [items, setItems] = useState<RegistryItem[]>(() => registryCache?.items ?? []);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(() => registryCache?.error ?? '');
  const [pullRef, setPullRef] = useState('');
  const [pullOpen, setPullOpen] = useState(false);
  const [pulling, setPulling] = useState(false);
  const [restored] = useState(() => Boolean(registryCache));
  const mutationPending = useDockerOperationPending(sessionId);
  const requestIdRef = useRef(0);

  useEffect(() => {
    // 只缓存已完成的查询，避免把新关键词和上一轮结果一起存成"可直接恢复"的缓存。
    if (loading || query.trim() !== submitted) return;
    registryCache = { query, submitted, page, pageSize, count, items, error };
  }, [query, submitted, page, pageSize, count, items, error, loading]);

  const load = useCallback(async (rawQuery: string, targetPage: number) => {
    const keyword = rawQuery.trim();
    setSubmitted(keyword);
    setQuery(rawQuery);
    setLoading(true);
    setError('');
    const requestId = requestIdRef.current + 1;
    requestIdRef.current = requestId;
    // 空关键词展示 Docker Hub 官方镜像库，有词时走搜索。
    const payload: DockerPayload = keyword
      ? await searchDockerHub(keyword, targetPage)
      : await listPopularDockerHub(targetPage);
    // 快速清空/连点时分页请求可能乱序返回，只接受最后一次。
    if (requestId !== requestIdRef.current) return;
    setLoading(false);
    if (!payload.success) {
      setError(dockerPayloadMessage(payload));
      setItems([]);
      setCount(0);
      setPageSize(0);
      return;
    }
    setItems((payload.items || []) as RegistryItem[]);
    setCount(payload.count || 0);
    setPage(payload.page || targetPage);
    setPageSize(payload.pageSize || 20);
  }, []);

  useEffect(() => {
    if (!restored) void load('', 1);
  }, [restored, load]);

  const totalPages = pageSize > 0 ? Math.max(1, Math.ceil(count / pageSize)) : 1;

  const handlePull = async () => {
    if (mutationPending) return;
    const ref = pullRef.trim();
    if (!ref) return;
    setPulling(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, 'image.pull', { ref }, engine);
    setPulling(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    addToast(t('镜像已拉取：{ref}', { ref }), 'success');
    setPullRef('');
    setPullOpen(false);
  };

  let listContent;
  if (loading) {
    listContent = <div className="docker-state">{t('加载中...')}</div>;
  } else if (error) {
    listContent = (
      <div className="docker-state docker-state-error">
        <div className="docker-error-text">{error}</div>
        <Button size="sm" onClick={() => void load(submitted, 1)}>{t('重试')}</Button>
      </div>
    );
  } else if (items.length === 0) {
    listContent = (
      <div className="docker-state">
        <Cloud size={24} />
        <div>
          {submitted
            ? t('没有找到镜像')
            : t('搜索 Docker Hub 镜像，或点击下面的关键词')}
        </div>
        {!submitted ? (
          <div className="docker-registry-suggestions">
            {SUGGESTIONS.map((name) => (
              <button key={name} type="button" className="docker-chip" onClick={() => void load(name, 1)}>
                {name}
              </button>
            ))}
          </div>
        ) : null}
      </div>
    );
  } else {
    listContent = (
      <div className="docker-container-list">
        {items.map((item) => (
          <div className="docker-container-card" key={item.fullName}>
            <div className="docker-container-avatar" aria-hidden="true">
              <DockerLogo size={22} />
            </div>
            <div className="docker-container-body">
              <div className="docker-container-head">
                <strong className="docker-container-name" title={item.fullName}>{item.name}</strong>
                {item.official ? <span className="docker-badge docker-badge-running">{t('官方')}</span> : null}
              </div>
              <div className="docker-container-meta">
                <span>↓ {formatCount(item.pulls)}</span>
                <span><Star size={11} /> {formatCount(item.stars)}</span>
                <span className="docker-registry-desc" title={item.description}>{item.description || '-'}</span>
              </div>
            </div>
            <div className="docker-container-actions">
              <button
                type="button"
                className="docker-icon-btn docker-icon-btn-success"
                title={t('拉取镜像')}
                aria-label={t('拉取镜像')}
                disabled={pulling || mutationPending}
                onClick={() => { setPullRef(dockerHubPullReference(engine, item.name, item.fullName)); setPullOpen(true); }}
              >
                <Download size={14} />
              </button>
            </div>
          </div>
        ))}
      </div>
    );
  }

  return (
    <div className="docker-tab">
      <div className="docker-toolbar">
        <div className="docker-search">
          <Search size={13} />
          <input
            id={`docker-registry-search-${sessionId}`}
            className="docker-search-input"
            value={query}
            placeholder={t('搜索 Docker Hub 镜像')}
            onChange={(event) => {
              const value = event.target.value;
              setQuery(value);
              // 清空输入框立即回到 Docker Hub 官方镜像列表。
              if (value.trim() === '' && submitted !== '') {
                void load('', 1);
              }
            }}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.preventDefault();
                void load(query, 1);
              }
            }}
          />
        </div>
        <Button size="sm" variant="ghost" onClick={() => void load(submitted, page)} disabled={loading}>
          <RefreshCw size={13} className={loading ? 'spin' : undefined} /> {t('刷新')}
        </Button>
      </div>
      {listContent}
      <div className="docker-container-footer">
        <span>{t('共 {count} 项', { count })}</span>
        {pageSize > 0 ? (
          <div className="docker-pagination">
            <Button size="sm" variant="ghost" disabled={loading || page <= 1} onClick={() => void load(submitted, page - 1)} aria-label={t('上一页')}>
              <ChevronLeft size={13} />
            </Button>
            <span>{t('第 {page} / {total} 页', { page, total: totalPages })}</span>
            <Button size="sm" variant="ghost" disabled={loading || page >= totalPages} onClick={() => void load(submitted, page + 1)} aria-label={t('下一页')}>
              <ChevronRight size={13} />
            </Button>
          </div>
        ) : null}
      </div>
      <Modal
        open={pullOpen}
        onClose={() => (pulling || mutationPending ? undefined : setPullOpen(false))}
        title={t('拉取镜像')}
        size="sm"
        footer={(
          <>
          <Button size="sm" onClick={() => setPullOpen(false)} disabled={pulling || mutationPending}>{t('取消')}</Button>
          <Button size="sm" variant="primary" onClick={() => void handlePull()} disabled={pulling || mutationPending || !pullRef.trim()}>
            {pulling || mutationPending ? t('正在拉取...') : t('拉取')}
            </Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('镜像名称')}</span>
          <input id="docker-registry-pull-ref" className="docker-input" value={pullRef} placeholder="nginx:latest" onChange={(event) => setPullRef(event.target.value)} />
        </label>
        <p className="docker-hint">{t('拉取在服务器端执行，会使用服务器已配置的代理与加速源。')}</p>
      </Modal>
    </div>
  );
}
