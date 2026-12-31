import test from 'node:test';
import assert from 'node:assert/strict';
import { buildDownloadConflictOptionsPayload } from '../src/utils/fileManagerTransfer.ts';

test('下载选项包含设置里的最大并发文件数', () => {
  const payload = JSON.parse(buildDownloadConflictOptionsPayload({
    strategy: 'auto_rename',
    maxConcurrentFiles: 6,
  }));
  assert.equal(payload.maxConcurrentFiles, 6);
  assert.equal(payload.strategy, 'auto_rename');
});

test('未配置或非法的并发数不写入 payload，交给后端默认值', () => {
  for (const value of [undefined, 0, -1, 'abc']) {
    const payload = JSON.parse(buildDownloadConflictOptionsPayload({ strategy: 'diff_overwrite', maxConcurrentFiles: value }));
    assert.equal('maxConcurrentFiles' in payload, false, `value=${String(value)}`);
  }
});

test('覆盖参数优先于基础设置里的并发数', () => {
  const payload = JSON.parse(buildDownloadConflictOptionsPayload(
    { strategy: 'diff_overwrite', maxConcurrentFiles: 6 },
    { maxConcurrentFiles: 2 },
  ));
  assert.equal(payload.maxConcurrentFiles, 2);
  assert.equal(payload.strategy, 'diff_overwrite');
});
