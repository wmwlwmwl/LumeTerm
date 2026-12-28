import test from 'node:test';
import assert from 'node:assert/strict';
import { reorderByKey, resolveTabDropTarget } from '../src/utils/tabReorder.ts';

const tabs = [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'd' }];
const key = (item: { id: string }) => item.id;
const ids = (items: Array<{ id: string }>) => items.map((item) => item.id).join('');

test('拖到目标之前/之后会移动到对应位置', () => {
  assert.equal(ids(reorderByKey(tabs, key, 'a', 'c', 'before')), 'bacd');
  assert.equal(ids(reorderByKey(tabs, key, 'a', 'c', 'after')), 'bcad');
  assert.equal(ids(reorderByKey(tabs, key, 'd', 'a', 'before')), 'dabc');
  assert.equal(ids(reorderByKey(tabs, key, 'b', 'd', 'after')), 'acdb');
});

test('无效拖拽返回原数组且不修改入参', () => {
  assert.equal(reorderByKey(tabs, key, 'a', 'a', 'after'), tabs);
  assert.equal(reorderByKey(tabs, key, 'x', 'a', 'after'), tabs);
  assert.equal(reorderByKey(tabs, key, 'a', 'x', 'after'), tabs);
  assert.equal(ids(tabs), 'abcd');
});

test('拖拽落点按重叠超过较窄标签一半计算，宽窄标签互换都能及时换位', () => {
  // 三个 100px 宽的标签：a 0-100，b 100-200，c 200-300
  const equal = [
    { id: 'a', left: 0, right: 100, width: 100 },
    { id: 'b', left: 100, right: 200, width: 100 },
    { id: 'c', left: 200, right: 300, width: 100 },
  ];
  // 拖 a 向右：右边缘越过 b 左边缘 + 50（即压到一半）就排到 b 后
  assert.deepEqual(resolveTabDropTarget(equal, 'a', 51, 100, 1), { targetId: 'b', side: 'after' });
  assert.equal(resolveTabDropTarget(equal, 'a', 49, 100, 1), null);
  assert.deepEqual(resolveTabDropTarget(equal, 'a', 151, 100, 1), { targetId: 'c', side: 'after' });
  // 拖 c 向左：左边缘越过 b 右边缘 - 50 就排到 b 前
  assert.deepEqual(resolveTabDropTarget(equal, 'c', 149, 100, -1), { targetId: 'b', side: 'before' });
  assert.deepEqual(resolveTabDropTarget(equal, 'c', 49, 100, -1), { targetId: 'a', side: 'before' });

  // 宽标签 b（200px）拖到窄标签 a（100px）上：压住 a 一半即换位，不需要完全盖住
  const uneven = [
    { id: 'a', left: 0, right: 100, width: 100 },
    { id: 'b', left: 100, right: 300, width: 200 },
    { id: 'c', left: 300, right: 400, width: 100 },
  ];
  assert.deepEqual(resolveTabDropTarget(uneven, 'b', 49, 200, -1), { targetId: 'a', side: 'before' });
  assert.equal(resolveTabDropTarget(uneven, 'b', 51, 200, -1), null);
  // 窄标签 a 拖到宽标签 b 上：压住 b 一半（即 a 自身一半）即换位
  assert.deepEqual(resolveTabDropTarget(uneven, 'a', 51, 100, 1), { targetId: 'b', side: 'after' });
  assert.equal(resolveTabDropTarget(uneven, 'a', 49, 100, 1), null);
});
