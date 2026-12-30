import { useEffect, useRef, useState } from 'react';
import type { I18nKey } from '../../../i18n.ts';
import { translateTerminalAssignmentError, type TerminalAssignmentCandidate } from './composerTypes.ts';

type LooseT = (key: I18nKey, vars?: Record<string, unknown>) => string;

interface UseAIComposerTerminalAssignmentOptions {
  terminalAssignmentRequired: boolean;
  onListCommandTerminalCandidates?: () => Promise<unknown> | unknown;
  onAssignToolTerminal?: (sessionId: string) => Promise<void> | void;
  t: LooseT;
}

export function useAIComposerTerminalAssignment({
  terminalAssignmentRequired,
  onListCommandTerminalCandidates,
  onAssignToolTerminal,
  t,
}: UseAIComposerTerminalAssignmentOptions) {
  const terminalAssignmentRef = useRef<HTMLDivElement | null>(null);
  const [terminalAssignmentOpen, setTerminalAssignmentOpen] = useState(false);
  const [terminalAssignmentLoading, setTerminalAssignmentLoading] = useState(false);
  const [terminalAssignmentSubmitting, setTerminalAssignmentSubmitting] = useState(false);
  const [terminalAssignmentCandidates, setTerminalAssignmentCandidates] = useState<TerminalAssignmentCandidate[]>([]);
  const [terminalAssignmentError, setTerminalAssignmentError] = useState('');
  const [terminalAssignmentSelectedIndex, setTerminalAssignmentSelectedIndex] = useState(0);
  const recommendedTerminalCandidate = terminalAssignmentCandidates.find((candidate) => candidate?.recommended) || terminalAssignmentCandidates[0] || null;
  const secondaryTerminalCandidates = recommendedTerminalCandidate
    ? terminalAssignmentCandidates.filter((candidate) => candidate?.sessionId !== recommendedTerminalCandidate.sessionId)
    : terminalAssignmentCandidates;
  const activeTerminalAssignmentCandidate = terminalAssignmentCandidates[terminalAssignmentSelectedIndex] || recommendedTerminalCandidate || null;
  useEffect(() => {
    if (!terminalAssignmentRequired) {
      setTerminalAssignmentOpen(false);
      setTerminalAssignmentLoading(false);
      setTerminalAssignmentSubmitting(false);
      setTerminalAssignmentCandidates([]);
      setTerminalAssignmentError('');
      setTerminalAssignmentSelectedIndex(0);
    }
  }, [terminalAssignmentRequired]);

  async function loadTerminalAssignmentCandidates() {
    if (typeof onListCommandTerminalCandidates !== 'function') {
      setTerminalAssignmentCandidates([]);
      setTerminalAssignmentSelectedIndex(0);
      setTerminalAssignmentError(t('终端候选能力未就绪'));
      return;
    }
    setTerminalAssignmentLoading(true);
    setTerminalAssignmentError('');
    try {
      const candidates = await onListCommandTerminalCandidates();
      const normalizedCandidates = Array.isArray(candidates)
        ? candidates
            .filter((candidate): candidate is Record<string, unknown> => !!candidate && typeof candidate === 'object')
            .filter((candidate) => typeof candidate.sessionId === 'string' && String(candidate.sessionId).trim())
            .map((candidate) => ({
              sessionId: String(candidate.sessionId).trim(),
              label: typeof candidate.label === 'string' && String(candidate.label).trim() ? String(candidate.label).trim() : String(candidate.sessionId).trim(),
              busy: candidate.busy === true,
              cwd: typeof candidate.cwd === 'string' ? String(candidate.cwd).trim() : '',
              current: candidate.current === true,
              recommended: candidate.recommended === true,
            }))
        : [];
      setTerminalAssignmentCandidates(normalizedCandidates);
      const recommendedIndex = normalizedCandidates.findIndex((candidate) => candidate.recommended);
      setTerminalAssignmentSelectedIndex(recommendedIndex >= 0 ? recommendedIndex : 0);
    } catch (error) {
      setTerminalAssignmentCandidates([]);
      setTerminalAssignmentSelectedIndex(0);
      setTerminalAssignmentError(translateTerminalAssignmentError(error instanceof Error ? error.message : '', t));
    } finally {
      setTerminalAssignmentLoading(false);
    }
  }

  async function handleOpenTerminalAssignment() {
    if (terminalAssignmentLoading || terminalAssignmentSubmitting) {
      return;
    }
    setTerminalAssignmentOpen(true);
    await loadTerminalAssignmentCandidates();
  }

  async function handleAssignTerminalCandidate(targetSessionId: string) {
    const nextTargetSessionId = typeof targetSessionId === 'string' ? targetSessionId.trim() : '';
    if (!nextTargetSessionId || typeof onAssignToolTerminal !== 'function' || terminalAssignmentSubmitting) {
      return;
    }
    setTerminalAssignmentSubmitting(true);
    setTerminalAssignmentError('');
    try {
      await onAssignToolTerminal(nextTargetSessionId);
      setTerminalAssignmentOpen(false);
    } catch (error) {
      setTerminalAssignmentError(translateTerminalAssignmentError(error instanceof Error ? error.message : '', t));
    } finally {
      setTerminalAssignmentSubmitting(false);
    }
  }

  useEffect(() => {
    if (!terminalAssignmentOpen) {
      return undefined;
    }
    const handlePointerDown = (event: MouseEvent) => {
      if (terminalAssignmentRef.current && !terminalAssignmentRef.current.contains(event.target as Node)) {
        setTerminalAssignmentOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        setTerminalAssignmentOpen(false);
        return;
      }
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        setTerminalAssignmentSelectedIndex((current) => (
          terminalAssignmentCandidates.length === 0 ? 0 : (current + 1) % terminalAssignmentCandidates.length
        ));
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        setTerminalAssignmentSelectedIndex((current) => (
          terminalAssignmentCandidates.length === 0 ? 0 : (current - 1 + terminalAssignmentCandidates.length) % terminalAssignmentCandidates.length
        ));
        return;
      }
      if (event.key === 'Enter') {
        event.preventDefault();
        if (activeTerminalAssignmentCandidate?.sessionId) {
          void handleAssignTerminalCandidate(activeTerminalAssignmentCandidate.sessionId);
        }
      }
    };
    window.addEventListener('pointerdown', handlePointerDown);
    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('pointerdown', handlePointerDown);
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [activeTerminalAssignmentCandidate, terminalAssignmentCandidates.length, terminalAssignmentOpen]);

  return {
    terminalAssignmentRef,
    terminalAssignmentOpen,
    setTerminalAssignmentOpen,
    terminalAssignmentLoading,
    terminalAssignmentSubmitting,
    terminalAssignmentCandidates,
    terminalAssignmentSelectedIndex,
    setTerminalAssignmentSelectedIndex,
    terminalAssignmentError,
    recommendedTerminalCandidate,
    secondaryTerminalCandidates,
    activeTerminalAssignmentCandidate,
    handleOpenTerminalAssignment,
    handleAssignTerminalCandidate,
  };
}
