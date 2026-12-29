import type { ReactNode } from 'react';
import Tiptop from '../Tiptop.tsx';
import { cn } from '../../utils/cn.ts';

interface IconActionButtonProps {
  title: string;
  active?: boolean;
  onClick?: () => void;
  className?: string;
  children?: ReactNode;
}

export default function IconActionButton({ title, active = false, onClick, className, children }: IconActionButtonProps) {
  return (
    <Tiptop text={title} placement="bottom">
      <button
        type="button"
        aria-label={title}
        onClick={onClick}
        className={cn(
          'inline-flex items-center justify-center w-[30px] h-[30px] rounded-[var(--radius-sm)] border cursor-pointer transition-colors duration-[80ms]',
          active
            ? 'text-accent bg-accent-dim border-accent-border'
            : 'text-secondary bg-transparent border-transparent',
          className,
        )}
      >
        {children}
      </button>
    </Tiptop>
  );
}
