import test from 'node:test';
import assert from 'node:assert/strict';
import { resolveGroupDropPosition } from '../src/utils/groupDrop.ts';

const blocks = [
  { groupName: 'g1', top: 100, bottom: 160 },
  { groupName: 'g2', top: 160, bottom: 400 },
  { groupName: 'g3', top: 400, bottom: 460 },
];

test('首组整块都判定为移到最前', () => {
  assert.deepEqual(resolveGroupDropPosition(blocks, 110), { groupName: 'g1', position: 'before', lineTop: 100 });
  assert.deepEqual(resolveGroupDropPosition(blocks, 155), { groupName: 'g1', position: 'before', lineTop: 100 });
});

test('末组整块都判定为移到最后', () => {
  assert.deepEqual(resolveGroupDropPosition(blocks, 405), { groupName: 'g3', position: 'after', lineTop: 460 });
  assert.deepEqual(resolveGroupDropPosition(blocks, 455), { groupName: 'g3', position: 'after', lineTop: 460 });
});

test('中间组按中点分前/后', () => {
  assert.deepEqual(resolveGroupDropPosition(blocks, 200), { groupName: 'g2', position: 'before', lineTop: 160 });
  assert.deepEqual(resolveGroupDropPosition(blocks, 350), { groupName: 'g2', position: 'after', lineTop: 400 });
});

test('首组上方与末组下方空白区域也能落点', () => {
  assert.deepEqual(resolveGroupDropPosition(blocks, 20), { groupName: 'g1', position: 'before', lineTop: 100 });
  assert.deepEqual(resolveGroupDropPosition(blocks, 900), { groupName: 'g3', position: 'after', lineTop: 460 });
});

test('没有分组时返回 null', () => {
  assert.equal(resolveGroupDropPosition([], 120), null);
});
