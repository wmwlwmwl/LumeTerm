import test from 'node:test';
import assert from 'node:assert/strict';
import {
  removeEndedRootTerminalPaneLayouts,
  type TerminalPaneLayout,
} from '../src/utils/terminalPaneLayout.ts';

test('根终端结束时分屏布局移除，其余终端回归独立标签', () => {
  const layouts: Record<string, TerminalPaneLayout> = {
    root: { sessionId: 's1', rootTerminalId: 'root', panes: [{ terminalId: 'child', cells: ['tr'] }] },
    other: { sessionId: 's2', rootTerminalId: 'other', panes: [] },
  };
  const result = removeEndedRootTerminalPaneLayouts(layouts, 's1', ['root']);
  assert.equal(result.changed, true);
  assert.deepEqual(Object.keys(result.layouts), ['other']);
  assert.equal(result.layouts.other, layouts.other);
});

test('仅分屏成员结束时不删除布局', () => {
  const layouts: Record<string, TerminalPaneLayout> = {
    root: { sessionId: 's1', rootTerminalId: 'root', panes: [{ terminalId: 'child', cells: ['tr'] }] },
  };
  const result = removeEndedRootTerminalPaneLayouts(layouts, 's1', ['child']);
  assert.equal(result.changed, false);
  assert.equal(result.layouts.root, layouts.root);
});

test('其他会话的根终端结束不影响当前会话布局', () => {
  const layouts: Record<string, TerminalPaneLayout> = {
    root: { sessionId: 's1', rootTerminalId: 'root', panes: [] },
  };
  const result = removeEndedRootTerminalPaneLayouts(layouts, 's2', ['root']);
  assert.equal(result.changed, false);
  assert.equal(result.layouts.root, layouts.root);
});
