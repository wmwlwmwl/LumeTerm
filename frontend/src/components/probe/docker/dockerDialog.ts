import { t } from '../../../i18n.ts';

export async function confirmDockerAction(message: string): Promise<boolean> {
  const dialog = window.lumeDialog;
  if (!dialog) {
    return window.confirm(message);
  }
  const result = await dialog.confirm(message, t('操作确认'));
  if (typeof result === 'boolean') {
    return result;
  }
  return Boolean(result && result.confirmed);
}

export async function alertDockerError(message: string): Promise<void> {
  const text = String(message || '').trim() || t('操作失败');
  if (!window.lumeDialog) {
    window.alert(text);
    return;
  }
  await window.lumeDialog.alert(text, t('提示'));
}
