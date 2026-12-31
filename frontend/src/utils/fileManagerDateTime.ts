// 日期格式化（按 locale 缓存 Intl.DateTimeFormat，无 i18n 依赖，可独立单测）
const dateTimeFormatCache = new Map<string, Intl.DateTimeFormat>();
const DATE_FORMAT_OPTIONS: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit',
};

function getDateTimeFormat(locale: string) {
  let formatter = dateTimeFormatCache.get(locale);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat(locale, DATE_FORMAT_OPTIONS);
    dateTimeFormatCache.set(locale, formatter);
  }
  return formatter;
}

export function formatDateTime(ts: unknown, locale: string) {
  const date = new Date(typeof ts === 'string' || typeof ts === 'number' ? ts : Number(ts) || 0);
  if (Number.isNaN(date.getTime())) {
    return date.toLocaleString(locale, DATE_FORMAT_OPTIONS);
  }
  return getDateTimeFormat(locale).format(date);
}
