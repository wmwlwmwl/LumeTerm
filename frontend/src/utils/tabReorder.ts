export type TabDropSide = 'before' | 'after';

export interface TabDropIndicator {
  tabId: string;
  side: TabDropSide;
}

export interface TabLayoutMetric {
  id: string;
  left: number;
  right: number;
  width: number;
}

// 被拖标签与相邻标签重叠超过较窄者一半时即视为越过：
// 向右拖看被拖标签右边缘，向左拖看左边缘，避免宽窄标签互换时“压住却不换位”。
export function resolveTabDropTarget(
  tabs: TabLayoutMetric[],
  draggedId: string,
  draggedLeft: number,
  draggedWidth: number,
  direction: -1 | 0 | 1,
): { targetId: string; side: TabDropSide } | null {
  const currentIndex = tabs.findIndex((tab) => tab.id === draggedId);
  if (currentIndex < 0) {
    return null;
  }
  const draggedRight = draggedLeft + draggedWidth;
  const others = tabs.filter((tab) => tab.id !== draggedId);
  let insertIndex = 0;
  others.forEach((tab) => {
    const originalIndex = tabs.indexOf(tab);
    const half = Math.min(draggedWidth, tab.width) / 2;
    let passed: boolean;
    if (direction > 0) {
      passed = draggedRight > tab.left + half;
    } else if (direction < 0) {
      passed = draggedLeft > tab.right - half;
    } else {
      passed = originalIndex < currentIndex;
    }
    if (passed) {
      insertIndex += 1;
    }
  });
  if (insertIndex === currentIndex) {
    return null;
  }
  if (insertIndex < currentIndex) {
    const target = others[insertIndex];
    return target ? { targetId: target.id, side: 'before' } : null;
  }
  const target = others[insertIndex - 1];
  return target ? { targetId: target.id, side: 'after' } : null;
}

export function reorderByKey<T>(
  items: T[],
  getKey: (item: T) => string,
  draggedKey: string,
  targetKey: string,
  side: TabDropSide,
): T[] {
  if (!draggedKey || !targetKey || draggedKey === targetKey) {
    return items;
  }
  const dragged = items.find((item) => getKey(item) === draggedKey);
  if (!dragged) {
    return items;
  }
  const next = items.filter((item) => getKey(item) !== draggedKey);
  const targetIndex = next.findIndex((item) => getKey(item) === targetKey);
  if (targetIndex < 0) {
    return items;
  }
  next.splice(side === 'after' ? targetIndex + 1 : targetIndex, 0, dragged);
  return next;
}
