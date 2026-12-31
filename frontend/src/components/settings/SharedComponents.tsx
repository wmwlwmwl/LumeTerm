import React from 'react';
import { RotateCcw } from 'lucide-react';
import { t as $t, type I18nKey } from '../../i18n.ts';
import { Switch } from '../ui';
import { cn } from '../../utils/cn.ts';
import { openExternalUrl } from '../../utils/openExternal.ts';

const SETTINGS_TAB_GAP = 14;

const SETTINGS_SECTION_TITLE_CLASS = 'text-base text-primary mb-1.5 font-semibold';

const SETTINGS_PANEL_CLASS = 'flex flex-col gap-1 bg-overlay p-3 rounded-[var(--radius-md)] border border-line-subtle shadow-sm';

/** 设置定义节点（来自 settingDefinitions.ts 的数据结构，字段按需取用） */
export interface SettingsDefinitionNode {
  id?: string;
  /** 翻译键（可能为空串表示无标题，消费方先判空再 t()） */
  titleKey?: I18nKey | '';
  descriptionKey?: I18nKey | '';
  type?: string;
  alias?: string;
  control?: string;
  stateKey?: string;
  when?: { field?: string; equals?: unknown };
  children?: SettingsDefinitionNode[];
  [key: string]: unknown;
}

interface SettingsTabRootProps {
  children?: React.ReactNode;
  gap?: number;
  style?: React.CSSProperties;
}

export function SettingsTabRoot({ children, gap = SETTINGS_TAB_GAP, style = {} }: SettingsTabRootProps) {
  return <div className="flex flex-col" style={{ gap, ...style }}>{children}</div>;
}

interface SettingsSectionTitleProps {
  children?: React.ReactNode;
  definition?: SettingsDefinitionNode;
  style?: React.CSSProperties;
}

export function SettingsSectionTitle({ children, definition, style = {} }: SettingsSectionTitleProps) {
  return <h3 data-settings-section-id={definition?.id} className={SETTINGS_SECTION_TITLE_CLASS} style={style}>{definition?.titleKey ? $t(definition.titleKey) : children}</h3>;
}

interface SettingsPanelProps extends React.HTMLAttributes<HTMLDivElement> {
  children?: React.ReactNode;
}

export function SettingsPanel({ children, style = {}, className, ...rest }: SettingsPanelProps) {
  return <div {...rest} className={cn(SETTINGS_PANEL_CLASS, className)} style={style}>{children}</div>;
}

export interface SettingsFieldProps {
  definition?: SettingsDefinitionNode;
  title?: React.ReactNode;
  description?: React.ReactNode;
  action?: React.ReactNode;
  children?: React.ReactNode;
  alignItems?: string;
  gap?: number;
  style?: React.CSSProperties;
}

export function SettingsField({ definition, title, description, action, children, alignItems = 'center', gap = 16, style = {} }: SettingsFieldProps) {
  const resolvedTitle = title ?? (definition?.titleKey ? $t(definition.titleKey) : title);
  const resolvedDescription = description ?? (definition?.descriptionKey ? $t(definition.descriptionKey) : description);
  return (
    <div
      data-settings-field-id={definition?.id}
      className={cn('flex', children ? 'flex-col gap-2' : 'justify-between flex-wrap')}
      style={children ? style : { alignItems, gap, ...style }}
    >
      <div className={cn('min-w-0', !children && '[flex:1_1_180px]')}>
        {resolvedTitle ? <div className="text-primary text-base">{resolvedTitle}</div> : null}
        {resolvedDescription ? <div className="text-tertiary text-xs">{resolvedDescription}</div> : null}
      </div>
      {children ? <div>{children}</div> : action}
    </div>
  );
}

export function SettingRow(props: SettingsFieldProps) {
  return <SettingsField {...props} />;
}

interface SettingsDividerProps {
  margin?: string;
}

export function SettingsDivider({ margin = '5px 0' }: SettingsDividerProps) {
  return <div className="border-t border-line" style={{ margin }} />;
}

interface ResetDefaultButtonProps {
  /** 当前字段名，用于无障碍标签 */
  label: string;
  /** 默认值展示文本（如 `15%`、`13px`） */
  defaultLabel: string;
  onClick: () => void;
}

/** 偏离出厂默认时显示的一键重置徽标，与背景可见度保持一致的外观 */
export function ResetDefaultButton({ label, defaultLabel, onClick }: ResetDefaultButtonProps) {
  const title = `${$t('恢复默认')} ${defaultLabel}`;
  return (
    <button
      type="button"
      title={title}
      aria-label={`${label} ${title}`}
      onClick={onClick}
      className="w-5 h-5 inline-flex items-center justify-center rounded-[var(--radius-sm)] border border-accent-border bg-accent-dim text-accent hover:bg-hover cursor-pointer transition-colors duration-[80ms] shrink-0"
    >
      <RotateCcw size={10} strokeWidth={2.5} />
    </button>
  );
}

interface ToggleSwitchProps {
  checked: boolean;
  onChange: () => void;
}

export function ToggleSwitch({ checked, onChange }: ToggleSwitchProps) {
  // ponytail: 旧实现是 div 无键盘可达性，统一收敛到 ui/Switch（button + role=switch）
  return <Switch checked={checked} onChange={onChange} />;
}

interface RadioOptionProps {
  selected: boolean;
  label: React.ReactNode;
  description?: React.ReactNode;
  onClick: () => void;
  definition?: SettingsDefinitionNode;
}

export function RadioOption({ selected, label, description, onClick, definition }: RadioOptionProps) {
  const buttonRef = React.useRef<HTMLButtonElement | null>(null);
  // 同组单选按钮共用 roving tabIndex：Tab 只停在当前选中项（无选中时停第一项）
  React.useEffect(() => {
    const button = buttonRef.current;
    const group = button?.closest('[role="radiogroup"]');
    if (!button || !group) return;
    const radios = Array.from(group.querySelectorAll<HTMLElement>('[role="radio"]'));
    const target = radios.find((radio) => radio.getAttribute('aria-checked') === 'true') || radios[0];
    radios.forEach((radio) => { radio.tabIndex = radio === target ? 0 : -1; });
  }, [selected]);
  const handleKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>) => {
    const group = event.currentTarget.closest('[role="radiogroup"]');
    if (!group) return;
    const radios = Array.from(group.querySelectorAll<HTMLElement>('[role="radio"]'));
    const index = radios.indexOf(event.currentTarget);
    if (index < 0) return;
    let nextIndex = index;
    if (event.key === 'ArrowRight' || event.key === 'ArrowDown') nextIndex = (index + 1) % radios.length;
    else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') nextIndex = (index - 1 + radios.length) % radios.length;
    else if (event.key === 'Home') nextIndex = 0;
    else if (event.key === 'End') nextIndex = radios.length - 1;
    else return;
    event.preventDefault();
    const next = radios[nextIndex];
    if (next && next !== event.currentTarget) {
      next.focus();
      next.click();
    }
  };
  return (
    <button
      ref={buttonRef}
      type="button"
      role="radio"
      aria-checked={selected}
      data-settings-field-id={definition?.id}
      onClick={onClick}
      onKeyDown={handleKeyDown}
      className={cn(
        'w-full text-left px-2.5 py-2 rounded-[var(--radius-sm)] cursor-pointer transition-all duration-[120ms] border',
        selected
          ? 'bg-accent-dim border-accent-border shadow-[inset_0_0_0_1px_var(--accent-border)]'
          : 'bg-overlay border-line hover:bg-hover hover:border-line',
      )}
    >
      <div className="min-w-0">
        <div className={cn('text-base font-semibold mb-0.5', selected ? 'text-primary' : 'text-secondary')}>{label}</div>
        {description ? <div className="text-xs text-tertiary [overflow-wrap:break-word]">{description}</div> : null}
      </div>
    </button>
  );
}

interface AboutLinkProps {
  icon: React.ReactNode;
  title: string;
  url: string;
  definition?: SettingsDefinitionNode;
}

export function AboutLink({ icon, title, url, definition }: AboutLinkProps) {
  return (
    <button
      type="button"
      data-settings-field-id={definition?.id}
      onClick={() => { void openExternalUrl(url); }}
      className="flex flex-col items-center justify-center gap-2.5 w-full px-3 py-4 min-h-24 rounded-[var(--radius-md)] cursor-pointer transition-all duration-[200ms] text-center border border-line hover:border-accent-border hover:bg-sunken shadow-sm hover:shadow-md"
    >
      <div className="flex items-center justify-center w-10 h-10 text-secondary">
        {icon}
      </div>
      <span className="text-sm font-semibold text-secondary leading-[1.4]">{title}</span>
    </button>
  );
}
