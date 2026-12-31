import { useState, useEffect, useCallback, useMemo } from 'react';
import { t as $t, useTranslation, type I18nKey } from '../../i18n.ts';
import { PROVIDER_LIST } from './sync/syncProviders.ts';
import { SETTINGS_SEARCH_DEFINITIONS, SETTINGS_SECTIONS } from './settingDefinitions';
import { buildSettingsSearchText, filterSettingsSearch } from './settingsSearch';

const TAB_LABELS: Record<string, I18nKey> = { general: '通用', network: '网络', fileManager: '文件管理器', appearance: '外观', shortcuts: '快捷键', sync: '同步与云', app: '关于' };

export interface SettingsSearchOptions {
  supportsWebviewGpuDisable: boolean;
  activeTab: string;
  syncProvider: string;
  setActiveTab: (tab: string) => void;
  setSyncProvider: (provider: string) => void;
}

interface PendingSettingsJump {
  targetId: string;
  sectionId: string;
}

export function useSettingsSearch({
  supportsWebviewGpuDisable,
  activeTab,
  syncProvider,
  setActiveTab,
  setSyncProvider,
}: SettingsSearchOptions) {
  const { lang } = useTranslation();
  const [settingsSearchQuery, setSettingsSearchQuery] = useState('');
  const [pendingSettingsJump, setPendingSettingsJump] = useState<PendingSettingsJump | null>(null);

  // settingDefinitions.ts 已类型化，直接使用导出定义
  const settingsSectionTitleMap = useMemo(() => Object.fromEntries(
    SETTINGS_SECTIONS.map((item): [string, string] => [item.id || '', item.titleKey ? $t(item.titleKey) : '']),
  ), [lang]);
  const availableSettingsSearchDefinitions = useMemo(() => SETTINGS_SEARCH_DEFINITIONS.filter((item) => {
    if (supportsWebviewGpuDisable) {
      return true;
    }
    return item.id !== 'general.section.rendering' && item.id !== 'general.webview-gpu';
  }), [supportsWebviewGpuDisable]);
  // 标题/描述/面包屑/关键词的翻译与拼接只在生效语言变化时做一次，输入时仅做过滤排序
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
  }), [availableSettingsSearchDefinitions, lang, settingsSectionTitleMap]);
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
    setPendingSettingsJump({ targetId: result.targetId ?? '', sectionId: result.section ?? '' });
  }, []);
  useEffect(() => {
    if (!pendingSettingsJump) {
      return undefined;
    }
    const { targetId, sectionId } = pendingSettingsJump;
    const targetSelector = `[data-settings-field-id="${targetId}"],[data-settings-section-id="${targetId}"]`;
    const sectionSelector = sectionId ? `[data-settings-section-id="${sectionId}"]` : '';
    let cancelled = false;
    let frameId = 0;
    let timeoutId = 0;
    let observer: MutationObserver | null = null;
    const clearHighlights = () => {
      document.querySelectorAll('[data-settings-highlight="true"]').forEach((node) => node.removeAttribute('data-settings-highlight'));
    };
    const reveal = (target: Element) => {
      cancelled = true;
      observer?.disconnect();
      window.clearTimeout(timeoutId);
      setPendingSettingsJump(null);
      clearHighlights();
      target.scrollIntoView({ block: 'center', behavior: 'smooth' });
      target.setAttribute('data-settings-highlight', 'true');
      window.setTimeout(() => {
        if (target.getAttribute('data-settings-highlight') === 'true') {
          target.removeAttribute('data-settings-highlight');
        }
      }, 1800);
    };
    const tryReveal = () => {
      if (cancelled) {
        return;
      }
      const target = document.querySelector(targetSelector);
      if (target) {
        reveal(target);
        return;
      }
      // 目标控件可能因前置条件未满足而未渲染（如未上传背景图时的可见度滑块），回退到所属分区标题
      const section = sectionSelector ? document.querySelector(sectionSelector) : null;
      if (section) {
        reveal(section);
      }
    };
    frameId = window.requestAnimationFrame(() => {
      if (cancelled) {
        return;
      }
      observer = new MutationObserver(tryReveal);
      observer.observe(document.body, { childList: true, subtree: true });
      timeoutId = window.setTimeout(() => {
        if (!cancelled) {
          setPendingSettingsJump(null);
        }
      }, 5000);
      tryReveal();
    });
    return () => {
      cancelled = true;
      window.cancelAnimationFrame(frameId);
      window.clearTimeout(timeoutId);
      observer?.disconnect();
    };
  }, [activeTab, pendingSettingsJump, syncProvider]);

  return {
    settingsSearchQuery,
    setSettingsSearchQuery,
    settingsSearchResults,
    handleSelectSettingsSearchResult,
  };
}

export type SettingsSearchResultItem = ReturnType<typeof useSettingsSearch>['settingsSearchResults'][number];
