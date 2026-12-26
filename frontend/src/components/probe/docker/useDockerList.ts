import { useCallback, useEffect, useRef, useState } from 'react';
import { listDockerResources } from './dockerApi.ts';
import { dockerPayloadMessage } from './dockerTypes.ts';

export function useDockerList<T>(
  sessionId: string,
  kind: string,
  mapItems: (items: unknown[]) => T[],
) {
  const [rows, setRows] = useState<T[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const mapItemsRef = useRef(mapItems);
  mapItemsRef.current = mapItems;
  // 初次加载与操作后的刷新可能重叠，只允许最新请求写回状态。
  const requestSeqRef = useRef(0);

  const reload = useCallback(async () => {
    if (!sessionId) {
      requestSeqRef.current += 1;
      setRows([]);
      setLoading(false);
      return;
    }
    const seq = ++requestSeqRef.current;
    setLoading(true);
    setError('');
    const payload = await listDockerResources(sessionId, kind);
    if (seq !== requestSeqRef.current) return;
    setRows(mapItemsRef.current(Array.isArray(payload.items) ? payload.items : []));
    setError(payload.success ? '' : dockerPayloadMessage(payload));
    setLoading(false);
  }, [sessionId, kind]);

  useEffect(() => {
    void reload();
  }, [reload]);

  return { rows, loading, error, reload };
}
