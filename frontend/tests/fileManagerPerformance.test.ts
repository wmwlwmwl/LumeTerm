import './support/nodeGlobals.ts';
import { getMeasureCalls } from './support/nodeGlobals.ts';
import test from 'node:test';
import assert from 'node:assert/strict';
import { sortFileManagerItems } from '../src/utils/fileManagerItems.ts';
import type { FileManagerFileItem } from '../src/utils/fileManagerItems.ts';
import { formatDateTime } from '../src/utils/fileManagerDateTime.ts';
import { clearFileListMeasureCache, measureFileListTextWidth, subscribeFileListMeasureCacheReset } from '../src/utils/fileListMeasure.ts';
import { getFileManagerPathCacheRevision, setSessionCachedFileManagerPathItems } from '../src/utils/fileWorkbench.ts';

function legacySortFileManagerItems(items: FileManagerFileItem[], sortField = 'name', sortDir = 'asc'): FileManagerFileItem[] {
  return [...(Array.isArray(items) ? items : [])].sort((a, b) => {
    if (a.isDirectory !== b.isDirectory) return a.isDirectory ? -1 : 1;
    let cmp = 0;
    switch (sortField) {
      case 'name': cmp = a.name.localeCompare(b.name); break;
      case 'size': cmp = (a.size || 0) - (b.size || 0); break;
      case 'permissions': cmp = (a.permission || '-').trim().localeCompare((b.permission || '-').trim()); break;
      case 'modified': cmp = new Date(a.modifyTime || 0).getTime() - new Date(b.modifyTime || 0).getTime(); break;
      default: cmp = 0;
    }
    return sortDir === 'asc' ? cmp : -cmp;
  });
}

const sampleItems: FileManagerFileItem[] = [
  { name: 'src', isDirectory: true, size: 0, permission: 'drwxr-xr-x', modifyTime: 1700000000000 },
  { name: 'docs', isDirectory: true, size: 0, permission: 'drwx------', modifyTime: 1600000000000 },
  { name: 'README.md', isDirectory: false, size: 2048, permission: '-rw-r--r--', modifyTime: 1720000000000 },
  { name: 'a.txt', isDirectory: false, size: 12, permission: '-rw-------', modifyTime: 1650000000000 },
  { name: 'Zeta.log', isDirectory: false, size: 2048, permission: '-rw-r--r--', modifyTime: 1720000000000 },
  { name: '10-file', isDirectory: false, size: 1024, permission: '-rwxr-xr-x', modifyTime: 1500000000000 },
  { name: '2-file', isDirectory: false, size: 1024, permission: '-rwxr-xr-x', modifyTime: 1500000000000 },
];

test('sortFileManagerItems 各字段升降序与旧实现排序结果一致', () => {
  for (const field of ['name', 'size', 'permissions', 'modified', 'unknown']) {
    for (const dir of ['asc', 'desc']) {
      const actual = sortFileManagerItems(sampleItems, field, dir).map((item) => item.name);
      const expected = legacySortFileManagerItems(sampleItems, field, dir).map((item) => item.name);
      assert.deepEqual(actual, expected, `field=${field} dir=${dir}`);
    }
  }
});

test('sortFileManagerItems 目录始终优先且不修改入参', () => {
  const original = sampleItems.map((item) => item.name);
  const sorted = sortFileManagerItems(sampleItems, 'name', 'desc');
  assert.deepEqual(sorted.slice(0, 2).every((item) => item.isDirectory), true);
  assert.deepEqual(sampleItems.map((item) => item.name), original);
});

test('formatDateTime 缓存输出与直接 toLocaleString 一致', () => {
  const options: Intl.DateTimeFormatOptions = { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' };
  for (const locale of ['zh-CN', 'en-US']) {
    for (const ts of [1700000000000, 1720000000000, '1700000000000']) {
      const expected = new Date(ts).toLocaleString(locale, options);
      assert.equal(formatDateTime(ts, locale), expected);
      assert.equal(formatDateTime(ts, locale), expected);
    }
    assert.equal(formatDateTime('not-a-date', locale), new Date('not-a-date').toLocaleString(locale, options));
  }
});

test('formatDateTime 在系统时区变化后使用新时区格式器', () => {
  const originalTZ = process.env.TZ;
  const options: Intl.DateTimeFormatOptions = { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' };
  try {
    process.env.TZ = 'UTC';
    const utcFormatted = formatDateTime(1700000000000, 'en-US');
    process.env.TZ = 'America/New_York';
    const nyFormatted = formatDateTime(1700000000000, 'en-US');
    assert.notEqual(nyFormatted, utcFormatted);
    assert.equal(nyFormatted, new Date(1700000000000).toLocaleString('en-US', options));
  } finally {
    if (originalTZ === undefined) {
      delete process.env.TZ;
    } else {
      process.env.TZ = originalTZ;
    }
  }
});

test('clearFileListMeasureCache 后相同文本会重新测量', () => {
  const before = getMeasureCalls();
  const first = measureFileListTextWidth('cache-clear.txt', '12px monospace');
  const afterFirst = getMeasureCalls();
  assert.equal(afterFirst, before + 1);
  clearFileListMeasureCache();
  const second = measureFileListTextWidth('cache-clear.txt', '12px monospace');
  assert.equal(second, first);
  assert.equal(getMeasureCalls(), afterFirst + 1);
});

test('缓存清空会通知订阅者，取消订阅后不再通知', () => {
  let notified = 0;
  const unsubscribe = subscribeFileListMeasureCacheReset(() => {
    notified += 1;
  });
  clearFileListMeasureCache();
  assert.equal(notified, 1);
  unsubscribe();
  clearFileListMeasureCache();
  assert.equal(notified, 1);
});

test('measureFileListTextWidth 相同 font+text 命中缓存，不重复测量', () => {
  const first = measureFileListTextWidth('hello.txt', '12px monospace');
  const callsAfterFirst = getMeasureCalls();
  const second = measureFileListTextWidth('hello.txt', '12px monospace');
  assert.equal(second, first);
  assert.equal(getMeasureCalls(), callsAfterFirst);
  const otherFont = measureFileListTextWidth('hello.txt', '600 12px sans-serif');
  assert.equal(otherFont, first);
  assert.equal(getMeasureCalls(), callsAfterFirst + 1);
});

test('路径缓存写入会递增修订号', () => {
  const before = getFileManagerPathCacheRevision();
  setSessionCachedFileManagerPathItems('perf-test-session', '/tmp', [{ name: 'a.txt' }]);
  assert.equal(getFileManagerPathCacheRevision(), before + 1);
});
