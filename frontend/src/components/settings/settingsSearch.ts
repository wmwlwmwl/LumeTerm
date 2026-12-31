export interface SettingsSearchEntry {
  id: string;
  type: string;
  tab: string;
  section: string;
  providerId: string;
  targetId: string;
  title: string;
  description: string;
  tabLabel: string;
  sectionLabel: string;
  breadcrumbLabels: string[];
  searchText: string;
}

export interface SettingsSearchResult extends SettingsSearchEntry {
  rank: number;
  typeRank: number;
}

const TYPE_PRIORITY: Record<string, number> = { action: 0, option: 1, field: 2, 'field-group': 3, section: 4 };

export function buildSettingsSearchText(parts: {
  breadcrumbLabels?: readonly string[];
  title?: string;
  description?: string;
  keywords?: readonly string[];
}): string {
  return [
    ...(parts.breadcrumbLabels || []),
    parts.title || '',
    parts.description || '',
    ...(parts.keywords || []),
  ].filter(Boolean).join(' ').toLowerCase();
}

export function filterSettingsSearch(entries: readonly SettingsSearchEntry[], query: string): SettingsSearchResult[] {
  const normalizedQuery = String(query || '').trim().toLowerCase();
  if (!normalizedQuery) {
    return [];
  }
  const deduped = new Map<string, SettingsSearchResult>();
  for (const entry of entries) {
    if (!entry.searchText.includes(normalizedQuery)) {
      continue;
    }
    const titleLower = entry.title.toLowerCase();
    const descriptionLower = entry.description.toLowerCase();
    const rank = titleLower.includes(normalizedQuery) ? 0 : (descriptionLower.includes(normalizedQuery) ? 1 : 2);
    const typeRank = Object.prototype.hasOwnProperty.call(TYPE_PRIORITY, entry.type) ? TYPE_PRIORITY[entry.type] : 9;
    const dedupeKey = `${entry.title}::${entry.breadcrumbLabels.join(' / ')}`;
    const nextResult: SettingsSearchResult = { ...entry, rank, typeRank };
    const previous = deduped.get(dedupeKey);
    if (!previous || nextResult.rank < previous.rank || (nextResult.rank === previous.rank && nextResult.typeRank < previous.typeRank)) {
      deduped.set(dedupeKey, nextResult);
    }
  }
  return Array.from(deduped.values()).sort((left, right) =>
    left.rank - right.rank
    || left.typeRank - right.typeRank
    || left.breadcrumbLabels.join(' / ').localeCompare(right.breadcrumbLabels.join(' / '))
    || left.title.localeCompare(right.title));
}
