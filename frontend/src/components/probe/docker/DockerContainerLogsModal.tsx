import { RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { runDockerOperation } from './dockerApi.ts';
import { alertDockerError } from './dockerDialog.ts';
import { dockerPayloadMessage } from './dockerTypes.ts';

export default function DockerContainerLogsModal({
  sessionId,
  containerId,
  containerName,
  open,
  onClose,
}: {
  sessionId: string;
  containerId: string;
  containerName: string;
  open: boolean;
  onClose: () => void;
}) {
  const [loading, setLoading] = useState(false);
  const [output, setOutput] = useState('');
  // 弹窗常驻挂载，只切容器时旧请求晚到会覆盖新容器的日志。
  const requestSeqRef = useRef(0);

  const load = useCallback(async () => {
    if (!containerId) return;
    const seq = ++requestSeqRef.current;
    setLoading(true);
    const payload = await runDockerOperation(sessionId, 'container.logs', { id: containerId, tail: 500 });
    if (seq !== requestSeqRef.current) return;
    setLoading(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    setOutput(String(payload.output || ''));
  }, [containerId, sessionId]);

  useEffect(() => {
    if (!open) {
      requestSeqRef.current += 1;
      return;
    }
    setOutput('');
    void load();
  }, [open, load]);

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`${t('日志')} ${containerName}`}
      size="lg"
      footer={(
        <>
          <Button size="sm" variant="ghost" onClick={() => void load()} disabled={loading}><RefreshCw size={13} /> {t('刷新')}</Button>
          <Button size="sm" onClick={onClose}>{t('关闭')}</Button>
        </>
      )}
    >
      {loading ? <div className="docker-state">{t('加载中...')}</div> : <pre className="docker-logs">{output || t('日志为空')}</pre>}
    </Modal>
  );
}
