import { ArrowRightLeft } from 'lucide-react';
import Tiptop from '../../Tiptop.tsx';
import { Switch } from '../../ui';

export function formatTokenCountInMillions(value: number) {
  return `${(value / 1000000).toFixed(6)}M`;
}

export interface PreviewPillProps {
  label: string;
  primary?: boolean;
}

export function PreviewPill({ label, primary = false }: PreviewPillProps) {
  return (
    <div
      className={`min-h-control w-full px-3 rounded-[var(--radius-sm)] border text-base font-semibold inline-flex items-center justify-center box-border ${
        primary
          ? 'border-accent-border bg-accent-dim text-accent'
          : 'border-line bg-transparent text-secondary'
      }`}
    >
      {label}
    </div>
  );
}

export interface PositionItem {
  key: string;
  label: string;
  primary?: boolean;
}

export interface PositionSelectorCardProps {
  title: string;
  description: string;
  items: PositionItem[];
  onToggle: () => void;
  toggleLabel: string;
}

export function PositionSelectorCard({ title, description, items, onToggle, toggleLabel }: PositionSelectorCardProps) {
  return (
    <div className="p-3.5 rounded-[var(--radius-md)] bg-canvas border border-line grid gap-3">
      <div className="grid gap-1">
        <div className="flex items-center justify-between gap-3">
          <div className="min-w-0 flex-1 text-base font-bold text-primary">{title}</div>
          <Tiptop text={toggleLabel}>
            <button
              type="button"
              onClick={onToggle}
              aria-label={toggleLabel}
              className="w-control h-control rounded-[var(--radius-sm)] border border-line bg-transparent hover:bg-hover text-secondary hover:text-primary inline-flex items-center justify-center transition-colors duration-[80ms] shrink-0 cursor-pointer"
            >
              <ArrowRightLeft size={14} />
            </button>
          </Tiptop>
        </div>
        <div className="text-sm text-tertiary leading-[1.6]">{description}</div>
      </div>
      <div
        className="min-h-[58px] p-3 rounded-[var(--radius-sm)] bg-overlay border border-line grid gap-2.5 items-center"
        style={{ gridTemplateColumns: `repeat(${items.length}, minmax(0, 1fr))` }}>
        {items.map((item) => (
          <PreviewPill key={item.key} label={item.label} primary={item.primary} />
        ))}
      </div>
    </div>
  );
}

export interface ToggleSwitchControlProps {
  checked: boolean;
  onChange: () => void;
}

export function ToggleSwitchControl({ checked, onChange }: ToggleSwitchControlProps) {
  return <Switch checked={checked} onChange={onChange} />;
}
