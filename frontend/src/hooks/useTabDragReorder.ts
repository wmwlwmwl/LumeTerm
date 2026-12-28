import { useCallback, useEffect, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import type React from 'react';
import { resolveTabDropTarget, type TabDropSide } from '../utils/tabReorder.ts';

export interface TabDragProps {
  'data-tab-drag-id': string;
  onPointerDown: (event: React.PointerEvent<HTMLElement>) => void;
}

const DRAG_THRESHOLD_PX = 5;

function findTabStrip(source: HTMLElement): HTMLElement | null {
  return source.parentElement;
}

function getStripTabs(strip: HTMLElement): HTMLElement[] {
  return Array.from(strip.querySelectorAll<HTMLElement>(':scope > [data-tab-drag-id]'));
}

// 读取布局位置时排除 FLIP 动画的 translateX，否则动画中途算出的中线会漂移导致来回抽搐
function getLayoutLeft(el: HTMLElement): number {
  const rect = el.getBoundingClientRect();
  const transform = getComputedStyle(el).transform;
  if (!transform || transform === 'none') {
    return rect.left;
  }
  const match = transform.match(/matrix\(([^)]+)\)/);
  if (!match) {
    return rect.left;
  }
  const translateX = Number(match[1].split(',')[4]);
  return Number.isFinite(translateX) ? rect.left - translateX : rect.left;
}

function captureTabLefts(strip: HTMLElement): Map<string, number> {
  const lefts = new Map<string, number>();
  getStripTabs(strip).forEach((el) => {
    const id = el.dataset.tabDragId;
    if (id) {
      lefts.set(id, el.getBoundingClientRect().left);
    }
  });
  return lefts;
}

// FLIP：换位后让其余标签从旧位置平滑滑到新位置，避免瞬间跳变
function animateTabsFrom(strip: HTMLElement, before: Map<string, number>) {
  getStripTabs(strip).forEach((el) => {
    const id = el.dataset.tabDragId;
    const prevLeft = id ? before.get(id) : undefined;
    if (prevLeft === undefined) {
      return;
    }
    el.getAnimations?.().forEach((animation) => animation.cancel());
    const dx = prevLeft - el.getBoundingClientRect().left;
    if (Math.abs(dx) < 0.5) {
      return;
    }
    el.animate(
      [{ transform: `translateX(${dx}px)` }, { transform: 'translateX(0)' }],
      { duration: 180, easing: 'cubic-bezier(0.2, 0, 0, 1)' },
    );
  });
}

export function useTabDragReorder(onReorder: (draggedId: string, targetId: string, side: TabDropSide) => void) {
  const [draggingId, setDraggingId] = useState('');
  const cleanupRef = useRef<(() => void) | null>(null);

  useEffect(() => () => cleanupRef.current?.(), []);

  const getTabDragProps = useCallback((tabId: string): TabDragProps => ({
    'data-tab-drag-id': tabId,
    onPointerDown: (event: React.PointerEvent<HTMLElement>) => {
      if (event.button !== 0) {
        return;
      }
      const sourceEl = event.currentTarget;
      const strip = findTabStrip(sourceEl);
      if (!strip) {
        return;
      }
      const startX = event.clientX;
      const startY = event.clientY;
      const startRect = sourceEl.getBoundingClientRect();
      const grabOffsetX = startX - startRect.left;
      const grabOffsetY = startY - startRect.top;
      let ghost: HTMLElement | null = null;
      let started = false;

      const cleanup = () => {
        window.removeEventListener('pointermove', onMove);
        window.removeEventListener('pointerup', onUp);
        window.removeEventListener('pointercancel', onCancel);
        window.removeEventListener('blur', onCancel);
        ghost?.remove();
        ghost = null;
        document.body.classList.remove('tab-dragging');
        setDraggingId('');
        cleanupRef.current = null;
      };

      const startDrag = () => {
        started = true;
        setDraggingId(tabId);
        document.body.classList.add('tab-dragging');
        ghost = sourceEl.cloneNode(true) as HTMLElement;
        ghost.removeAttribute('data-tab-drag-id');
        ghost.querySelectorAll('[data-tab-drag-id]').forEach((el) => el.removeAttribute('data-tab-drag-id'));
        ghost.style.cssText = [
          'position:fixed',
          `left:${startRect.left}px`,
          `top:${startRect.top}px`,
          `width:${startRect.width}px`,
          `height:${startRect.height}px`,
          'margin:0',
          'pointer-events:none',
          'z-index:9999',
          'opacity:0.92',
          'background:var(--surface-raised)',
          'box-shadow:0 6px 18px rgba(0,0,0,0.35)',
          'transform:scale(1.03)',
        ].join(';');
        document.body.appendChild(ghost);
      };

      const applyReorderAt = (draggedLeftX: number, direction: -1 | 0 | 1) => {
        const tabs = getStripTabs(strip);
        const metrics = tabs.map((el) => {
          const rect = el.getBoundingClientRect();
          const left = getLayoutLeft(el);
          return { id: el.dataset.tabDragId || '', left, right: left + rect.width, width: rect.width };
        });
        const draggedWidth = sourceEl.getBoundingClientRect().width;
        const target = resolveTabDropTarget(metrics, tabId, draggedLeftX, draggedWidth, direction);
        if (!target) {
          return;
        }
        const before = captureTabLefts(strip);
        // 同步提交 DOM，保证下一次 pointermove 计算落点时拿到的是最新顺序
        flushSync(() => onReorder(tabId, target.targetId, target.side));
        animateTabsFrom(strip, before);
      };

      let lastGhostLeft = startRect.left;
      let lastDirection: -1 | 0 | 1 = 0;

      const onMove = (moveEvent: PointerEvent) => {
        if (!started) {
          if (Math.hypot(moveEvent.clientX - startX, moveEvent.clientY - startY) < DRAG_THRESHOLD_PX) {
            return;
          }
          startDrag();
        }
        const stripRect = strip.getBoundingClientRect();
        const maxLeft = Math.max(stripRect.left, stripRect.right - startRect.width);
        const maxTop = Math.max(stripRect.top, stripRect.bottom - startRect.height);
        const nextLeft = Math.min(Math.max(moveEvent.clientX - grabOffsetX, stripRect.left), maxLeft);
        if (nextLeft > lastGhostLeft) {
          lastDirection = 1;
        } else if (nextLeft < lastGhostLeft) {
          lastDirection = -1;
        }
        lastGhostLeft = nextLeft;
        const ghostTop = Math.min(Math.max(moveEvent.clientY - grabOffsetY, stripRect.top), maxTop);
        if (ghost) {
          ghost.style.left = `${lastGhostLeft}px`;
          ghost.style.top = `${ghostTop}px`;
        }
        applyReorderAt(lastGhostLeft, lastDirection);
      };

      const onUp = () => {
        const wasDragging = started;
        if (wasDragging) {
          applyReorderAt(lastGhostLeft, lastDirection);
        }
        cleanup();
        if (wasDragging) {
          const swallowClick = (clickEvent: MouseEvent) => {
            clickEvent.preventDefault();
            clickEvent.stopPropagation();
          };
          window.addEventListener('click', swallowClick, true);
          window.setTimeout(() => window.removeEventListener('click', swallowClick, true), 0);
        }
      };

      const onCancel = () => {
        cleanup();
      };

      cleanupRef.current?.();
      cleanupRef.current = cleanup;
      window.addEventListener('pointermove', onMove);
      window.addEventListener('pointerup', onUp);
      window.addEventListener('pointercancel', onCancel);
      window.addEventListener('blur', onCancel);
    },
  }), [onReorder]);

  return { draggingId, getTabDragProps };
}
