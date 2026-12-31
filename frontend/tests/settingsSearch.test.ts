import test from 'node:test';
import assert from 'node:assert/strict';
import { buildSettingsSearchText, filterSettingsSearch, type SettingsSearchEntry } from '../src/components/settings/settingsSearch.ts';

function entry(overrides: Partial<SettingsSearchEntry> & { title: string; keywords?: readonly string[] }): SettingsSearchEntry {
  const { keywords, ...entryFields } = overrides;
  const base: SettingsSearchEntry = {
    id: entryFields.id || entryFields.title,
    type: entryFields.type || 'field',
    tab: entryFields.tab || 'general',
    section: entryFields.section || '',
    providerId: entryFields.providerId || '',
    targetId: entryFields.targetId || entryFields.id || entryFields.title,
    title: entryFields.title,
    description: entryFields.description || '',
    tabLabel: entryFields.tabLabel || '通用',
    sectionLabel: entryFields.sectionLabel || '',
    breadcrumbLabels: entryFields.breadcrumbLabels || ['通用'],
    searchText: entryFields.searchText || '',
  };
  base.searchText = entryFields.searchText || buildSettingsSearchText({
    breadcrumbLabels: base.breadcrumbLabels,
    title: base.title,
    description: base.description,
    keywords,
  });
  return base;
}

test('关键词别名参与搜索且不区分大小写', () => {
  const entries = [
    entry({ title: '禁用硬件加速', keywords: ['GPU', 'webview'] }),
    entry({ title: '界面语言', keywords: ['language'] }),
  ];
  assert.deepEqual(filterSettingsSearch(entries, 'gpu').map((item) => item.title), ['禁用硬件加速']);
  assert.deepEqual(filterSettingsSearch(entries, 'LANGUAGE').map((item) => item.title), ['界面语言']);
});

test('空查询返回空结果', () => {
  const entries = [entry({ title: '界面语言' })];
  assert.deepEqual(filterSettingsSearch(entries, ''), []);
  assert.deepEqual(filterSettingsSearch(entries, '   '), []);
});

test('标题命中排在描述命中之前，描述命中排在仅关键词命中之前', () => {
  const entries = [
    entry({ title: '代理节点管理', description: '添加并管理本地代理节点' }),
    entry({ title: '更新下载', description: '优先通过代理下载' }),
    entry({ title: '网络设置', description: '连接相关', keywords: ['代理'] }),
  ];
  const results = filterSettingsSearch(entries, '代理');
  assert.deepEqual(results.map((item) => item.title), ['代理节点管理', '更新下载', '网络设置']);
  assert.deepEqual(results.map((item) => item.rank), [0, 1, 2]);
});

test('同命中等级按类型优先级排序：action < option < field < field-group < section', () => {
  const entries = [
    entry({ id: 's', type: 'section', title: '同步' }),
    entry({ id: 'g', type: 'field-group', title: '同步服务' }),
    entry({ id: 'f', type: 'field', title: '同步加密' }),
    entry({ id: 'o', type: 'option', title: '同步选项' }),
    entry({ id: 'a', type: 'action', title: '同步操作' }),
  ];
  assert.deepEqual(
    filterSettingsSearch(entries, '同步').map((item) => item.id),
    ['a', 'o', 'f', 'g', 's'],
  );
});

test('同标题同面包屑去重时保留更优结果', () => {
  const entries = [
    entry({ id: 'slow', type: 'section', title: '代理', description: '', breadcrumbLabels: ['网络'] }),
    entry({ id: 'fast', type: 'field', title: '代理', description: '', breadcrumbLabels: ['网络'] }),
  ];
  const results = filterSettingsSearch(entries, '代理');
  assert.equal(results.length, 1);
  assert.equal(results[0].id, 'fast');
});

test('中文标题与面包屑可被匹配', () => {
  const entries = [entry({ title: '延迟检测间隔', description: '', breadcrumbLabels: ['网络', '监控刷新频率'] })];
  assert.equal(filterSettingsSearch(entries, '监控刷新').length, 1);
  assert.equal(filterSettingsSearch(entries, '延迟检测').length, 1);
  assert.equal(filterSettingsSearch(entries, '不存在的词').length, 0);
});
