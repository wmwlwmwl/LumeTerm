import React from 'react';
import { t as $t } from '../../../i18n.ts';
import { Button } from '../../ui';
import { Switch } from '../../ui/Switch';
import { ResetDefaultButton, SettingsDivider } from '../SharedComponents';
import { settings } from '../settingDefinitions';

const appearanceFields = settings.appearance.fields;

export interface BackgroundPanelProps {
  termBgImage: string;
  globalBgImage: string;
  globalCoverTerminal: boolean;
  onGlobalCoverTerminalChange: () => void;
  onBgUpload: (target: 'global' | 'terminal', e: React.ChangeEvent<HTMLInputElement>) => void;
  onBgReset: (target: 'global' | 'terminal') => void;
  termBgOpacity: number;
  globalBgOpacity: number;
  onBgOpacityChange: (target: 'global' | 'terminal', e: React.ChangeEvent<HTMLInputElement>) => void;
  globalIconOpacity: number;
  onGlobalIconOpacityChange: (e: React.ChangeEvent<HTMLInputElement>) => void;
}

function OpacityRow({ label, value, min, max, step, defaultValue, onChange, fieldId }: {
  label: string;
  value: number;
  min: string;
  max: string;
  step: string;
  /** 出厂默认值：偏离时显示一键重置徽标 */
  defaultValue?: number;
  onChange: (e: React.ChangeEvent<HTMLInputElement>) => void;
  fieldId?: string;
}) {
  const inputId = React.useId();
  const deviates = defaultValue !== undefined && Math.round(value * 100) !== Math.round(defaultValue * 100);
  return (
    <div data-settings-field-id={fieldId} className="flex justify-between items-center">
      <div className="text-base text-primary">{label}</div>
      <div className="flex items-center gap-3">
        <input id={inputId} type="range" min={min} max={max} step={step} value={value} onChange={onChange} />
        <span className="text-base w-8 text-right text-primary">{Math.round(value * 100)}%</span>
        {deviates ? (
          <ResetDefaultButton
            label={label}
            defaultLabel={`${Math.round(defaultValue * 100)}%`}
            onClick={() => onChange({ target: { value: String(defaultValue) } } as React.ChangeEvent<HTMLInputElement>)}
          />
        ) : null}
      </div>
    </div>
  );
}

/** 全局背景与终端背景两块并列展示，各自上传互不清除；「覆盖终端」开关决定终端显示哪张 */
export default function BackgroundPanel({
  termBgImage,
  globalBgImage,
  globalCoverTerminal,
  onGlobalCoverTerminalChange,
  onBgUpload,
  onBgReset,
  termBgOpacity,
  globalBgOpacity,
  onBgOpacityChange,
  globalIconOpacity,
  onGlobalIconOpacityChange,
}: BackgroundPanelProps) {
  const renderHeader = (target: 'global' | 'terminal', hasImage: boolean, title: string, desc: string, options: { extra?: React.ReactNode; fieldId?: string } = {}) => (
      <div data-settings-field-id={options.fieldId} className="flex items-center gap-3 flex-1 min-w-0">
      <div className="min-w-0 flex-1">
        <div className="text-base text-primary">{title}</div>
        <div className="text-xs text-tertiary">{desc}</div>
      </div>
      <div className="flex items-center gap-3 shrink-0">
        {options.extra}
        {hasImage && (
          <Button size="sm" onClick={() => onBgReset(target)}>{$t('恢复默认')}</Button>
        )}
        <label htmlFor={`appearance-bg-upload-${target}`} className="inline-flex items-center justify-center gap-1 min-h-6 py-[3px] px-[7px] rounded-sm text-sm font-medium leading-none whitespace-nowrap border select-none cursor-pointer transition-colors duration-[80ms] bg-raised text-secondary border-line hover:bg-hover hover:text-primary hover:border-focus active:bg-active focus-within:outline-2 focus-within:outline-offset-2 focus-within:outline-[var(--border-focus)]">
          {$t('上传图片')}
          <input id={`appearance-bg-upload-${target}`} type="file" accept="image/*" className="sr-only" onChange={(e) => onBgUpload(target, e)} />
        </label>
      </div>
    </div>
  );

  return (
    <>
      {/* ── 终端背景 ── */}
      {renderHeader('terminal', Boolean(termBgImage), $t('终端背景'), $t('设置终端显示区域的背景图片'), { fieldId: appearanceFields.terminalWallpaper.id })}
      {termBgImage ? (
        <>
          <SettingsDivider />
          <OpacityRow label={$t('终端背景可见度')} value={termBgOpacity} min="0" max="1" step="0.05" defaultValue={0.15} onChange={(e) => onBgOpacityChange('terminal', e)} fieldId={appearanceFields.wallpaperOpacity.id} />
        </>
      ) : null}
      <SettingsDivider />

      {/* ── 全局背景 ── */}
      {renderHeader(
        'global',
        Boolean(globalBgImage),
        $t('全局背景'),
        $t('作用于整个应用界面；开启覆盖终端后也应用于终端'),
        {
          fieldId: appearanceFields.globalWallpaper.id,
          extra: globalBgImage ? (
            <label data-settings-field-id={appearanceFields.globalCoverTerminal.id} className="flex items-center gap-2 cursor-pointer">
              <span className="text-sm text-secondary">{$t('覆盖终端')}</span>
              <Switch checked={globalCoverTerminal} onChange={onGlobalCoverTerminalChange} size="sm" />
            </label>
          ) : undefined,
        },
      )}
      {globalBgImage ? (
        <>
          <SettingsDivider />
          <OpacityRow label={$t('全局背景可见度')} value={globalBgOpacity} min="0" max="0.5" step="0.02" defaultValue={0.12} onChange={(e) => onBgOpacityChange('global', e)} fieldId={appearanceFields.globalWallpaperOpacity.id} />
        </>
      ) : null}
      <SettingsDivider />
      <OpacityRow label={$t('图标透明度')} value={globalIconOpacity} min="0.4" max="1" step="0.05" defaultValue={1} onChange={onGlobalIconOpacityChange} fieldId={appearanceFields.globalIconOpacity.id} />
    </>
  );
}
