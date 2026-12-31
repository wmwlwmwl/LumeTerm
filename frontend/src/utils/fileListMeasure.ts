// 文件列表列宽测量（无 React / i18n 依赖，可独立单测）
const fileListMeasureCanvas = typeof document !== 'undefined' ? document.createElement('canvas') : null;

const measureCache = new Map<string, number>();
const MEASURE_CACHE_LIMIT = 4096;

export function clearFileListMeasureCache() {
  measureCache.clear();
}

export function measureFileListTextWidth(text: unknown, font: unknown) {
  const cacheKey = `${String(font || '')}\u0000${String(text || '')}`;
  const cached = measureCache.get(cacheKey);
  if (cached !== undefined) {
    return cached;
  }
  if (!fileListMeasureCanvas) {
    return String(text || '').length * 8;
  }
  const ctx = fileListMeasureCanvas.getContext('2d');
  if (!ctx) {
    return String(text || '').length * 8;
  }
  ctx.font = String(font || '');
  const width = ctx.measureText(String(text || '')).width;
  if (measureCache.size >= MEASURE_CACHE_LIMIT) {
    measureCache.clear();
  }
  measureCache.set(cacheKey, width);
  return width;
}

export function clampFileListColumnWidth(width: number, min: number, max: number) {
  return Math.max(min, Math.min(max, Math.ceil(width)));
}
