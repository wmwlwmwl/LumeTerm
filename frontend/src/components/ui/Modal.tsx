import { useEffect, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { X } from 'lucide-react';
import { t } from '../../i18n.ts';
import { Z } from '../../constants/zIndex.ts';
import { useOverlayScrollLock } from '../../hooks/useOverlayScrollLock.ts';
import { ModalDragStrip } from './ModalDragStrip.tsx';

export type ModalSize = 'sm' | 'md' | 'lg' | 'xl';

// 弹窗可以叠加（例如表单上再开目录选择器），Esc 只应关闭最上层那个。
const modalStack: symbol[] = [];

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

  // 入栈顺序即打开顺序，Esc 只关闭栈顶弹窗。
  useEffect(() => {
    if (!open) return undefined;
    modalStack.push(modalId);
    return () => {
      const index = modalStack.lastIndexOf(modalId);
      if (index >= 0) modalStack.splice(index, 1);
    };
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
        className={`relative w-full overflow-y-auto bg-raised border border-line rounded-[var(--radius-lg)] shadow-xl animate-[slideUp_0.12s_ease] ${align === 'top' ? '' : 'max-h-[90vh]'} ${SIZE_CLASS[size]} ${panelClassName}`}
        style={panelStyle}
      >
        {hasHeader && (
          <div className="sticky top-0 z-10 flex items-center justify-between gap-2 bg-raised px-5 pt-4 pb-3">
            <div className="flex items-center gap-2 min-w-0 text-md font-semibold text-primary [&>svg]:shrink-0">
              {icon}
              {title}
            </div>
            {!hideClose && (
              <button
                type="button"
                aria-label={t('关闭')}
                onClick={onClose}
                className="shrink-0 inline-flex items-center justify-center w-[26px] h-[26px] rounded-sm border border-line bg-raised text-secondary cursor-pointer outline-none transition-colors duration-[80ms] hover:bg-hover hover:text-danger"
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
