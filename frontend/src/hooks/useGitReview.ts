import { useCallback, useEffect, useRef, useState } from 'react';

export interface GitChangeReview {
  reviewId: string;
  sessionId?: string;
  path?: string;
  toolName?: string;
  blocks?: unknown[];
  [key: string]: unknown;
}

const KEEP_ON_SESSION_SWITCH_KEY = 'gitReviewKeepOnSessionSwitch';

function normalizeReview(value: unknown): GitChangeReview | null {
  if (!value || typeof value !== 'object') {
    return null;
  }
  const source = value as Record<string, unknown>;
  const reviewId = typeof source.reviewId === 'string' ? source.reviewId.trim() : '';
  if (!reviewId) {
    return null;
  }
  return {
    ...source,
    reviewId,
  } as GitChangeReview;
}

export default function useGitReview(activeSessionId: string | null) {
  // 差异审阅窗口按会话保存：切走时隐藏，切回时恢复；右上角开关可改为切走即关闭
  const [reviewsBySession, setReviewsBySession] = useState<Record<string, GitChangeReview>>({});
  const [keepOnSessionSwitch, setKeepOnSessionSwitchState] = useState(
    () => localStorage.getItem(KEEP_ON_SESSION_SWITCH_KEY) !== 'false',
  );
  const previousActiveSessionIdRef = useRef(activeSessionId);

  const setKeepOnSessionSwitch = useCallback((next: boolean) => {
    setKeepOnSessionSwitchState(next);
    localStorage.setItem(KEEP_ON_SESSION_SWITCH_KEY, String(next));
  }, []);

  useEffect(() => {
    const previousSessionId = previousActiveSessionIdRef.current;
    if (previousSessionId === activeSessionId) {
      return;
    }
    previousActiveSessionIdRef.current = activeSessionId;
    if (keepOnSessionSwitch || !previousSessionId) {
      return;
    }
    // 关闭策略：离开会话时丢弃该会话的差异窗口，切回不恢复
    setReviewsBySession((prev) => {
      if (!prev[previousSessionId]) {
        return prev;
      }
      const next = { ...prev };
      delete next[previousSessionId];
      return next;
    });
  }, [activeSessionId, keepOnSessionSwitch]);

  useEffect(() => {
    const handleOpen = (event: Event) => {
      const detail = (event as CustomEvent<{ review?: unknown }>).detail || {};
      const review = normalizeReview(detail.review);
      const sessionId = typeof review?.sessionId === 'string' ? review.sessionId.trim() : '';
      if (!review || !sessionId) {
        return;
      }
      setReviewsBySession((prev) => ({ ...prev, [sessionId]: review }));
    };
    const handleClose = (event: Event) => {
      const detail = (event as CustomEvent<{ reviewId?: unknown }>).detail || {};
      const reviewId = typeof detail.reviewId === 'string' ? detail.reviewId.trim() : '';
      setReviewsBySession((prev) => {
        if (!reviewId) {
          return Object.keys(prev).length > 0 ? {} : prev;
        }
        let changed = false;
        const next: Record<string, GitChangeReview> = {};
        Object.entries(prev).forEach(([sessionId, review]) => {
          if (review.reviewId === reviewId) {
            changed = true;
            return;
          }
          next[sessionId] = review;
        });
        return changed ? next : prev;
      });
    };
    window.addEventListener('git-change-review-required', handleOpen);
    window.addEventListener('git-change-review-clear', handleClose);
    return () => {
      window.removeEventListener('git-change-review-required', handleOpen);
      window.removeEventListener('git-change-review-clear', handleClose);
    };
  }, []);

  return { gitReviews: reviewsBySession, keepOnSessionSwitch, setKeepOnSessionSwitch };
}
