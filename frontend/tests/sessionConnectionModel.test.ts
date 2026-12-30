import assert from 'node:assert/strict'
import test from 'node:test'
import {
  isTerminalChannelLimitError,
  normalizeAIWorkspaceReconnectTerminals,
  remapAIWorkspaceTabSnapshotGroups,
  TERMINAL_RETIRE_DELAY_MS,
} from '../src/utils/sessionConnectionModel.ts'

test('normalizeAIWorkspaceReconnectTerminals 去重、补标签并合并 AI 标签工作区', () => {
  assert.deepEqual(
    normalizeAIWorkspaceReconnectTerminals(
      [
        { id: ' t2 ', label: ' shell ' },
        { id: 't1', label: '' },
        { id: 't2', label: 'dup' },
        { id: '' },
        null,
      ],
      ' t2 ',
      'fallback-id',
      '终端',
      { t3: { tabs: [] }, t1: { tabs: [] }, ' ': {} },
    ),
    [
      { id: 't2', label: 'shell' },
      { id: 't1', label: '终端2' },
      { id: 't3', label: '终端3' },
    ],
  )
  assert.deepEqual(normalizeAIWorkspaceReconnectTerminals([], '', 'fallback-id', '终端'), [
    { id: 'fallback-id', label: '终端' },
  ])
  assert.deepEqual(normalizeAIWorkspaceReconnectTerminals(null, 'missing', 'fallback-id', '终端', { ai: {} }), [
    { id: 'ai', label: '终端1' },
  ])
})

test('remapAIWorkspaceTabSnapshotGroups 仅保留已映射的终端分组', () => {
  const groupA = { tabs: ['a'] }
  const groupB = { tabs: ['b'] }
  assert.deepEqual(
    remapAIWorkspaceTabSnapshotGroups({ oldA: groupA, oldB: groupB, dropped: {} }, { oldA: 'newA', oldB: 'newB' }),
    { newA: groupA, newB: groupB },
  )
  assert.deepEqual(remapAIWorkspaceTabSnapshotGroups(null, { oldA: 'newA' }), {})
})

test('通道额度错误识别与终端回收延迟常量保持不变', () => {
  assert.equal(isTerminalChannelLimitError(new Error('rpc: TERMINAL_CHANNEL_LIMIT reached')), true)
  assert.equal(isTerminalChannelLimitError('permission denied'), false)
  assert.equal(TERMINAL_RETIRE_DELAY_MS, 30000)
})
