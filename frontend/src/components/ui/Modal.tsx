import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { X } from 'lucide-react';
import { t } from '../../i18n.ts';
import { Z } from '../../constants/zIndex.ts';
import { useOverlayScrollLock } from '../../hooks/useOverlayScrollLock.ts';
import { ModalDragStrip } from './ModalDragStrip.tsx';

export type ModalSize = 'sm' | 'md' | 'lg' | 'xl';

// 弹窗可以叠加（例如表单上再开目录选择器），Esc 与 Tab 焦点陷阱只应作用于最上层那个。
const modalStack: symbol[] = [];

/** 把当前弹窗层压入栈顶，返回移除函数。独立 portal 的弹窗（如 GlobalDialog）也要入栈。 */
export function pushModalLayer(id: symbol): () => void {
  modalStack.push(id);
  return () => {
    const index = modalStack.lastIndexOf(id);
    if (index >= 0) modalStack.splice(index, 1);
  };
}

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',');

const SIZE_CLASS: Record<ModalSize, string> = {
  sm: 'max-w-[420px]',
  md: 'max-w-[560px]',
  lg: 'max-w-[800px]',
  xl: 'max-w-[1100px]',
};

export interface ModalProps {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  ariaLabel?: string;
  icon?: ReactNode;
  footer?: ReactNode;
  size?: ModalSize;
  align?: 'center' | 'top';
  zIndex?: number;
  closeOnOverlay?: boolean;
  closeOnEscape?: boolean;
  hideClose?: boolean;
  panelClassName?: string;
  bodyClassName?: string;
  panelStyle?: React.CSSProperties;
  overlayProps?: React.HTMLAttributes<HTMLDivElement>;
  children: ReactNode;
}

export function Modal({
  open,
  onClose,
  title,
  ariaLabel,
  icon,
  footer,
  size = 'md',
  align = 'center',
  zIndex = Z.MODAL,
  closeOnOverlay = true,
  closeOnEscape = true,
  hideClose = false,
  panelClassName = '',
  bodyClassName = '',
  panelStyle,
  overlayProps,
  children,
}: ModalProps) {
  const [modalId] = useState(() => Symbol('modal'));
  const panelRef = useRef<HTMLDivElement | null>(null);
  const titleId = useId();

  // 入栈顺序即打开顺序，Esc 只关闭栈顶弹窗。
  useEffect(() => {
    if (!open) return undefined;
    return pushModalLayer(modalId);
  }, [open, modalId]);

  useEffect(() => {
    if (!open || !closeOnEscape) return undefined;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (modalStack[modalStack.length - 1] !== modalId) return;
      e.stopPropagation();
      onClose();
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, [open, closeOnEscape, onClose, modalId]);

  // 打开时把焦点移入弹窗，关闭后归还给触发元素。
  useEffect(() => {
    if (!open) return undefined;
    const previouslyFocused = document.activeElement as HTMLElement | null;
    // 内容自身已用 autoFocus 把焦点放进来时保留该焦点，不要抢到首个控件
    const focusAlreadyInside = Boolean(previouslyFocused && panelRef.current?.contains(previouslyFocused));
    const frame = requestAnimationFrame(() => {
      const panel = panelRef.current;
      if (!panel) return;
      if (panel.contains(document.activeElement)) return;
      const first = Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR))
        .find((element) => element.getClientRects().length > 0);
      (first ?? panel).focus({ preventScroll: true });
    });
    return () => {
      cancelAnimationFrame(frame);
      if (!focusAlreadyInside && previouslyFocused?.isConnected) {
        previouslyFocused.focus({ preventScroll: true });
      }
    };
  }, [open]);

  // 仅最上层弹窗拦截 Tab，避免焦点逃到背后的界面。
  useEffect(() => {
    if (!open) return undefined;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Tab') return;
      if (modalStack[modalStack.length - 1] !== modalId) return;
      const panel = panelRef.current;
      if (!panel) return;
      const focusables = Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR))
        .filter((element) => element.getClientRects().length > 0);
      if (focusables.length === 0) {
        e.preventDefault();
        panel.focus({ preventScroll: true });
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      const active = document.activeElement as HTMLElement | null;
      if (e.shiftKey && (active === first || !panel.contains(active))) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && (active === last || !panel.contains(active))) {
        e.preventDefault();
        first.focus();
      }
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, [open, modalId]);

  useOverlayScrollLock(open);

  if (!open) return null;

  const hasHeader = title != null || !hideClose;

  const overlayNode = (
    <div
      data-modal-overlay="true"
      className={`fixed inset-0 flex ${align === 'top' ? 'items-start pt-[52px]' : 'items-center'} justify-center bg-scrim animate-[fadeIn_0.12s_ease]`}
      style={{ zIndex, isolation: 'isolate' }}
      {...overlayProps}
      onMouseDown={(e) => {
        if (closeOnOverlay && e.target === e.currentTarget) onClose();
      }}
    >
      <ModalDragStrip />
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={title != null ? titleId : undefined}
        aria-label={title == null ? ariaLabel : undefined}
        tabIndex={-1}
        className={`relative w-full overflow-y-auto bg-raised border border-line rounded-[var(--radius-lg)] shadow-xl animate-[slideUp_0.12s_ease] outline-none ${align === 'top' ? '' : 'max-h-[90vh]'} ${SIZE_CLASS[size]} ${panelClassName}`}
        style={panelStyle}
      >
        {hasHeader && (
          <div className="sticky top-0 z-10 flex items-center justify-between gap-2 bg-raised px-5 pt-4 pb-3">
            <div id={title != null ? titleId : undefined} className="flex items-center gap-2 min-w-0 text-md font-semibold text-primary [&>svg]:shrink-0">
              {icon}
              {title}
            </div>
            {!hideClose && (
              <button
                type="button"
                aria-label={t('关闭')}
                onClick={onClose}
                className="shrink-0 inline-flex items-center justify-center w-8 h-8 rounded-[var(--radius-sm)] border border-line bg-raised text-secondary cursor-pointer outline-none transition-colors duration-[80ms] hover:bg-hover hover:text-danger"
              >
                <X size={16} />
              </button>
            )}
          </div>
        )}
        <div className={`flex flex-col gap-3 px-5 py-4 ${bodyClassName}`}>{children}</div>
        {footer != null && (
          <div className="sticky bottom-0 z-10 flex justify-end gap-2 border-t border-line bg-raised px-5 pt-3 pb-4">{footer}</div>
        )}
      </div>
    </div>
  );

  if (typeof document !== 'undefined' && document.body) {
    return createPortal(overlayNode, document.body);
  }
  return overlayNode;
}
