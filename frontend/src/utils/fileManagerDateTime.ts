// 日期格式化（按 locale + 本地时区缓存 Intl.DateTimeFormat，无 i18n 依赖，可独立单测）
const dateTimeFormatCache = new Map<string, Intl.DateTimeFormat>();
const DATE_FORMAT_OPTIONS: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit',
};
// 解析时区 ID 需要新建 Intl 对象（与 toLocaleString 同量级开销），按秒节流；
// 时区偏移读取很便宜，每次参与缓存键，切时区/夏令时能立即换用新格式器。
const TIME_ZONE_ID_CHECK_INTERVAL_MS = 1000;
let cachedTimeZoneId = '';
let lastTimeZoneIdCheckAt = 0;

function getCurrentTimeZoneKey() {
  const now = Date.now();
  if (!cachedTimeZoneId || now - lastTimeZoneIdCheckAt >= TIME_ZONE_ID_CHECK_INTERVAL_MS) {
    lastTimeZoneIdCheckAt = now;
    cachedTimeZoneId = Intl.DateTimeFormat().resolvedOptions().timeZone || '';
  }
  return `${new Date().getTimezoneOffset()}\u0000${cachedTimeZoneId}`;
}

function getDateTimeFormat(locale: string, timeZoneKey: string) {
  const cacheKey = `${locale}\u0000${timeZoneKey}`;
  let formatter = dateTimeFormatCache.get(cacheKey);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat(locale, DATE_FORMAT_OPTIONS);
    dateTimeFormatCache.set(cacheKey, formatter);
  }
  return formatter;
}

export function formatDateTime(ts: unknown, locale: string) {
  const date = new Date(typeof ts === 'string' || typeof ts === 'number' ? ts : Number(ts) || 0);
  if (Number.isNaN(date.getTime())) {
    return date.toLocaleString(locale, DATE_FORMAT_OPTIONS);
  }
  return getDateTimeFormat(locale, getCurrentTimeZoneKey()).format(date);
}
