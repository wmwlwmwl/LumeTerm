export interface GroupBlock {
  groupName: string;
  top: number;
  bottom: number;
}

export interface GroupDropResolution {
  groupName: string;
  position: 'before' | 'after';
  lineTop: number;
}

/**
 * 分组拖拽落点：按整组区块判定。
 * 首组整块都算「移到最前」，末组整块都算「移到最后」，中间组按中点分前/后，
 * 避免首尾分组内容很少时落点区域过小。
 */
export function resolveGroupDropPosition(blocks: GroupBlock[], clientY: number): GroupDropResolution | null {
  if (blocks.length === 0) return null;
  const first = blocks[0];
  if (clientY <= first.top) {
    return { groupName: first.groupName, position: 'before', lineTop: first.top };
  }
  const last = blocks[blocks.length - 1];
  if (clientY >= last.bottom) {
    return { groupName: last.groupName, position: 'after', lineTop: last.bottom };
  }
  const idx = blocks.findIndex((block) => clientY >= block.top && clientY < block.bottom);
  if (idx < 0) return null;
  const block = blocks[idx];
  let position: 'before' | 'after';
  if (idx === 0) {
    position = 'before';
  } else if (idx === blocks.length - 1) {
    position = 'after';
  } else {
    position = clientY < block.top + (block.bottom - block.top) / 2 ? 'before' : 'after';
  }
  return {
    groupName: block.groupName,
    position,
    lineTop: position === 'before' ? block.top : block.bottom,
  };
}
