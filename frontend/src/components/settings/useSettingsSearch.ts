import { useState, useEffect, useCallback, useMemo } from 'react';
import { t as $t, type I18nKey } from '../../i18n.ts';
import { PROVIDER_LIST } from './sync/syncProviders.ts';
import { SETTINGS_SEARCH_DEFINITIONS, SETTINGS_SECTIONS } from './settingDefinitions';
import { buildSettingsSearchText, filterSettingsSearch } from './settingsSearch';

const TAB_LABELS: Record<string, I18nKey> = { general: '通用', network: '网络', fileManager: '文件管理器', appearance: '外观', shortcuts: '快捷键', sync: '同步与云', app: '关于' };

export interface SettingsSearchOptions {
  language: string;
  supportsWebviewGpuDisable: boolean;
  activeTab: string;
  syncProvider: string;
  setActiveTab: (tab: string) => void;
  setSyncProvider: (provider: string) => void;
}

export function useSettingsSearch({
  language,
  supportsWebviewGpuDisable,
  activeTab,
  syncProvider,
  setActiveTab,
  setSyncProvider,
}: SettingsSearchOptions) {
  const [settingsSearchQuery, setSettingsSearchQuery] = useState('');
  const [pendingSettingsScrollTargetId, setPendingSettingsScrollTargetId] = useState('');

  // settingDefinitions.ts 已类型化，直接使用导出定义
  const settingsSectionTitleMap = useMemo(() => Object.fromEntries(
    SETTINGS_SECTIONS.map((item): [string, string] => [item.id || '', item.titleKey ? $t(item.titleKey) : '']),
  ), [language]);
  const availableSettingsSearchDefinitions = useMemo(() => SETTINGS_SEARCH_DEFINITIONS.filter((item) => {
    if (supportsWebviewGpuDisable) {
      return true;
    }
    return item.id !== 'general.section.rendering' && item.id !== 'general.webview-gpu';
  }), [supportsWebviewGpuDisable]);
  // 标题/描述/面包屑/关键词的翻译与拼接只在语言变化时做一次，输入时仅做过滤排序
  const settingsSearchIndex = useMemo(() => availableSettingsSearchDefinitions.map((item) => {
    const title = item.titleKey ? $t(item.titleKey) : '';
    const description = item.descriptionKey ? $t(item.descriptionKey) : '';
    const tabLabel = TAB_LABELS[item.tab] ? $t(TAB_LABELS[item.tab]) : '';
    const sectionLabel = item.section && item.section !== item.id ? (settingsSectionTitleMap[item.section] || '') : '';
    const breadcrumbLabels = Array.isArray(item.breadcrumbTitleKeys) && item.breadcrumbTitleKeys.length > 0
      ? item.breadcrumbTitleKeys.map((key) => $t(key)).filter(Boolean)
      : [tabLabel, sectionLabel].filter(Boolean);
    return {
      ...item,
      title,
      description,
      tabLabel,
      sectionLabel,
      breadcrumbLabels,
      searchText: buildSettingsSearchText({ breadcrumbLabels, title, description, keywords: item.keywords }),
    };
  }), [availableSettingsSearchDefinitions, language, settingsSectionTitleMap]);
  const settingsSearchResults = useMemo(
    () => filterSettingsSearch(settingsSearchIndex, settingsSearchQuery),
    [settingsSearchIndex, settingsSearchQuery],
  );
  type SettingsSearchResultItem = (typeof settingsSearchResults)[number];
  const handleSelectSettingsSearchResult = useCallback((result: SettingsSearchResultItem) => {
    if (!result) {
      return;
    }
    if (result.tab === 'sync') {
      const nextSyncProvider = result.providerId || '';
      if (PROVIDER_LIST.some((item) => item.id === nextSyncProvider)) {
        setSyncProvider(nextSyncProvider);
      }
    }
    setActiveTab(result.tab);
    setPendingSettingsScrollTargetId(result.targetId ?? '');
  }, []);
  useEffect(() => {
    if (!pendingSettingsScrollTargetId) {
      return undefined;
    }
    let cancelled = false;
    let frameId = 0;
    let attempts = 0;
    // 目标页签可能按需懒加载，元素出现前逐帧重试（约 1 秒后放弃）
    const revealTarget = () => {
      if (cancelled) {
        return;
      }
      document.querySelectorAll('[data-settings-highlight="true"]').forEach((node) => node.removeAttribute('data-settings-highlight'));
      const target = document.querySelector(`[data-settings-field-id="${pendingSettingsScrollTargetId}"],[data-settings-section-id="${pendingSettingsScrollTargetId}"]`);
      if (!target) {
        attempts += 1;
        if (attempts < 60) {
          frameId = window.requestAnimationFrame(revealTarget);
        } else {
          setPendingSettingsScrollTargetId('');
        }
        return;
      }
      setPendingSettingsScrollTargetId('');
      target.scrollIntoView({ block: 'center', behavior: 'smooth' });
      target.setAttribute('data-settings-highlight', 'true');
      window.setTimeout(() => {
        if (target.getAttribute('data-settings-highlight') === 'true') {
          target.removeAttribute('data-settings-highlight');
        }
      }, 1800);
    };
    frameId = window.requestAnimationFrame(revealTarget);
    return () => {
      cancelled = true;
      window.cancelAnimationFrame(frameId);
    };
  }, [activeTab, pendingSettingsScrollTargetId, syncProvider]);

  return {
    settingsSearchQuery,
    setSettingsSearchQuery,
    settingsSearchResults,
    handleSelectSettingsSearchResult,
  };
}

export type SettingsSearchResultItem = ReturnType<typeof useSettingsSearch>['settingsSearchResults'][number];
