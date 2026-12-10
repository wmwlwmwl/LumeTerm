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

  const reload = useCallback(async () => {
    if (!sessionId) {
      setRows([]);
      setLoading(false);
      return;
    }
    setLoading(true);
    setError('');
    const payload = await listDockerResources(sessionId, kind);
    setRows(mapItemsRef.current(Array.isArray(payload.items) ? payload.items : []));
    setError(payload.success ? '' : dockerPayloadMessage(payload));
    setLoading(false);
  }, [sessionId, kind]);

  useEffect(() => {
    void reload();
  }, [reload]);

  return { rows, loading, error, reload };
}
