import assert from 'node:assert/strict'
import test from 'node:test'
import { clampPtyCols, clampPtyRows, PTY_MIN_COLS, PTY_MIN_ROWS, readTermCellSize } from '../src/components/terminal/terminalPtyModel.ts'

test('readTermCellSize 读取 xterm 私有渲染尺寸并处理缺失', () => {
  assert.deepEqual(readTermCellSize(null), { w: 0, h: 0 })
  assert.deepEqual(readTermCellSize({} as never), { w: 0, h: 0 })
  const term = {
    _core: { _renderService: { dimensions: { css: { cell: { width: 8.5, height: 17.25 } } } } },
  }
  assert.deepEqual(readTermCellSize(term as never), { w: 8.5, h: 17.25 })
})

test('PTY 列行下限钳制保持最小可用尺寸', () => {
  assert.equal(PTY_MIN_COLS, 20)
  assert.equal(PTY_MIN_ROWS, 2)
  assert.equal(clampPtyCols(0), 20)
  assert.equal(clampPtyCols(20), 20)
  assert.equal(clampPtyCols(139), 139)
  assert.equal(clampPtyRows(1), 2)
  assert.equal(clampPtyRows(2), 2)
  assert.equal(clampPtyRows(42), 42)
})
