import { useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react';
import { useTranslation } from '../../i18n.ts';
import { formatRate } from '../../utils/probeFormatting.ts';
import { CARD_SHELL, HISTORY_SIZE } from './networkTypes.ts';

const CHART_HEIGHT = 170;
const PAD = { left: 76, right: 14, top: 12, bottom: 24 };

function niceStep(rawStep: number): number {
  if (!Number.isFinite(rawStep) || rawStep <= 0) return 1;
  const exponent = Math.floor(Math.log10(rawStep));
  const base = 10 ** exponent;
  const fraction = rawStep / base;
  const niceFraction = fraction <= 1 ? 1 : fraction <= 2 ? 2 : fraction <= 2.5 ? 2.5 : fraction <= 3 ? 3 : fraction <= 4 ? 4 : fraction <= 5 ? 5 : 10;
  return niceFraction * base;
}

function buildScale(maxValue: number): { max: number; step: number; ticks: number[] } {
  const safeMax = Number.isFinite(maxValue) && maxValue > 0 ? maxValue : 1;
  const step = niceStep(safeMax / 5);
  const max = Math.ceil(safeMax / step - 1e-9) * step;
  const ticks: number[] = [];
  for (let value = 0; value <= max + step * 1e-6; value += step) {
    ticks.push(Number(value.toFixed(6)));
  }
  return { max, step, ticks };
}

function buildAxisFormatter(maxValue: number, step: number): (kb: number) => string {
  let unit = 'KB/s';
  let divisor = 1;
  if (maxValue >= 1024 * 1024) {
    unit = 'GB/s';
    divisor = 1024 * 1024;
  } else if (maxValue >= 1024) {
    unit = 'MB/s';
    divisor = 1024;
  } else if (maxValue < 1) {
    unit = 'B/s';
    divisor = 1 / 1024;
  }
  const stepInUnit = step / divisor;
  const decimals = stepInUnit >= 1
    ? (Math.abs(stepInUnit - Math.round(stepInUnit)) < 1e-6 ? 0 : 1)
    : stepInUnit >= 0.1 ? 1 : 2;
  return (kb: number) => `${kb <= 0 ? '0' : (kb / divisor).toFixed(decimals)} ${unit}`;
}

function pad2(value: number): string {
  return String(value).padStart(2, '0');
}

function formatClock(timestamp: number, withSeconds: boolean): string {
  const date = new Date(timestamp);
  const base = `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
  return withSeconds ? `${base}:${pad2(date.getSeconds())}` : base;
}

function formatDateTime(timestamp: number): string {
  const date = new Date(timestamp);
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}`;
}

export interface NetworkTrafficChartProps {
  up: number[];
  down: number[];
  times: number[];
  intervalSeconds: number;
  updatedAt: number | null;
}

export function NetworkTrafficChart({ up, down, times, intervalSeconds, updatedAt }: NetworkTrafficChartProps) {
  const { t } = useTranslation();
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const svgRef = useRef<SVGSVGElement | null>(null);
  const [width, setWidth] = useState(640);
  const [hoverIndex, setHoverIndex] = useState<number | null>(null);

  useEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const update = () => setWidth(Math.max(260, Math.round(el.clientWidth)));
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const count = Math.min(HISTORY_SIZE, Math.max(up.length, down.length));
  const interval = Number.isFinite(intervalSeconds) && intervalSeconds > 0 ? intervalSeconds : 3;
  const plotWidth = Math.max(10, width - PAD.left - PAD.right);
  const plotHeight = CHART_HEIGHT - PAD.top - PAD.bottom;
  const anchorTime = updatedAt ?? Date.now();

  const sampleTimes = useMemo(() => {
    const resolved: number[] = [];
    for (let i = 0; i < count; i += 1) {
      const time = times[i];
      resolved.push(Number.isFinite(time) && time > 0 ? time : anchorTime - (count - 1 - i) * interval * 1000);
    }
    return resolved;
  }, [anchorTime, count, interval, times]);
  const endTime = count > 0 ? sampleTimes[count - 1] : anchorTime;
  const startTime = count > 1 && sampleTimes[0] < endTime
    ? sampleTimes[0]
    : endTime - (HISTORY_SIZE - 1) * interval * 1000;
  const timeSpan = Math.max(1, endTime - startTime);

  const scale = useMemo(() => {
    let max = 0;
    for (const value of up) max = Math.max(max, value || 0);
    for (const value of down) max = Math.max(max, value || 0);
    return buildScale(max);
  }, [up, down]);
  const formatAxis = useMemo(() => buildAxisFormatter(scale.max, scale.step), [scale]);

  const xForTime = (time: number) => {
    const ratio = Math.max(0, Math.min(1, (time - startTime) / timeSpan));
    return PAD.left + ratio * plotWidth;
  };
  const xFor = (index: number) => xForTime(sampleTimes[index]);
  const yFor = (value: number) => PAD.top + plotHeight - (Math.max(0, value || 0) / scale.max) * plotHeight;

  const pointsFor = (data: number[]) => {
    const points: string[] = [];
    for (let i = 0; i < count; i += 1) {
      points.push(`${xFor(i).toFixed(1)},${yFor(data[i] || 0).toFixed(1)}`);
    }
    return points.join(' ');
  };

  const tickFractions = plotWidth >= 360 ? [0, 1 / 3, 2 / 3, 1] : [0, 0.5, 1];
  const withSeconds = interval <= 1;
  const xTicks = tickFractions.map((fraction) => ({
    x: PAD.left + fraction * plotWidth,
    label: formatClock(startTime + fraction * timeSpan, withSeconds),
  }));

  const handleMouseMove = (event: ReactMouseEvent<SVGSVGElement>) => {
    if (count <= 0) return;
    const rect = svgRef.current?.getBoundingClientRect();
    if (!rect || rect.width <= 0) return;
    const vbX = ((event.clientX - rect.left) / rect.width) * width;
    const ratio = (vbX - PAD.left) / plotWidth;
    if (ratio < -0.02 || ratio > 1.02) {
      setHoverIndex(null);
      return;
    }
    const targetTime = startTime + Math.max(0, Math.min(1, ratio)) * timeSpan;
    let nearest = 0;
    let nearestDiff = Infinity;
    for (let i = 0; i < count; i += 1) {
      const diff = Math.abs(sampleTimes[i] - targetTime);
      if (diff < nearestDiff) {
        nearestDiff = diff;
        nearest = i;
      }
    }
    setHoverIndex(nearest);
  };

  const activeHover = hoverIndex != null && hoverIndex < count ? hoverIndex : null;
  const hoverUp = activeHover != null ? (up[activeHover] || 0) : 0;
  const hoverDown = activeHover != null ? (down[activeHover] || 0) : 0;
  const hoverTime = activeHover != null ? sampleTimes[activeHover] : endTime;

  return (
    <div className={`${CARD_SHELL} p-3`}>
      <div className="flex items-center gap-3 text-sm text-tertiary mb-2">
        <span className="flex items-center gap-1.5">
          <span className="inline-block w-2 h-2 rounded-full" style={{ background: 'var(--success)' }} />
          {t('上传')}
        </span>
        <span className="flex items-center gap-1.5">
          <span className="inline-block w-2 h-2 rounded-full" style={{ background: 'var(--accent)' }} />
          {t('下载')}
        </span>
      </div>
      <div ref={wrapRef} className="relative w-full">
        <svg
          ref={svgRef}
          width={width}
          height={CHART_HEIGHT}
          viewBox={`0 0 ${width} ${CHART_HEIGHT}`}
          role="img"
          aria-label={t('网络监控')}
          className="block select-none"
          onMouseMove={handleMouseMove}
          onMouseLeave={() => setHoverIndex(null)}
        >
          {scale.ticks.map((tick) => {
            const y = yFor(tick);
            return (
              <g key={tick}>
                <line x1={PAD.left} x2={PAD.left + plotWidth} y1={y} y2={y} stroke="var(--border-subtle)" strokeWidth={1} />
                <text x={PAD.left - 8} y={y + 4} textAnchor="end" fontSize={11} fill="var(--text-tertiary)" className="font-mono">
                  {formatAxis(tick)}
                </text>
              </g>
            );
          })}
          {xTicks.map((tick, index) => (
            <text key={index} x={tick.x} y={CHART_HEIGHT - 6} textAnchor="middle" fontSize={11} fill="var(--text-tertiary)" className="font-mono">
              {tick.label}
            </text>
          ))}
          {count > 1 ? (
            <>
              <polyline points={pointsFor(up)} fill="none" stroke="var(--success)" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" />
              <polyline points={pointsFor(down)} fill="none" stroke="var(--accent)" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" />
            </>
          ) : null}
          {count > 0 ? (
            <>
              <circle cx={xFor(count - 1)} cy={yFor(up[count - 1] || 0)} r={3} fill="var(--success)" />
              <circle cx={xFor(count - 1)} cy={yFor(down[count - 1] || 0)} r={3} fill="var(--accent)" />
            </>
          ) : null}
          {activeHover != null ? (
            <g>
              <line x1={xFor(activeHover)} x2={xFor(activeHover)} y1={PAD.top} y2={PAD.top + plotHeight} stroke="var(--border)" strokeWidth={1} strokeDasharray="3 3" />
              <circle cx={xFor(activeHover)} cy={yFor(hoverUp)} r={3.5} fill="var(--success)" stroke="var(--surface-raised)" strokeWidth={1.5} />
              <circle cx={xFor(activeHover)} cy={yFor(hoverDown)} r={3.5} fill="var(--accent)" stroke="var(--surface-raised)" strokeWidth={1.5} />
            </g>
          ) : null}
        </svg>
        {activeHover != null ? (
          <div
            className="pointer-events-none absolute top-2 z-10 min-w-[190px] rounded-[var(--radius-sm)] border border-line bg-raised px-3 py-2 text-xs shadow-md"
            style={{ left: Math.max(110, Math.min(width - 110, xFor(activeHover))), transform: 'translateX(-50%)' }}
          >
            <div className="text-primary font-bold font-mono mb-1.5">{formatDateTime(hoverTime)}</div>
            <div className="flex items-center gap-2 text-tertiary mb-1">
              <span className="inline-block w-2 h-2 rounded-full shrink-0" style={{ background: 'var(--success)' }} />
              <span className="truncate">{t('上传')}:</span>
              <span className="ml-auto font-mono text-primary whitespace-nowrap">{formatRate(hoverUp)}</span>
            </div>
            <div className="flex items-center gap-2 text-tertiary">
              <span className="inline-block w-2 h-2 rounded-full shrink-0" style={{ background: 'var(--accent)' }} />
              <span className="truncate">{t('下载')}:</span>
              <span className="ml-auto font-mono text-primary whitespace-nowrap">{formatRate(hoverDown)}</span>
            </div>
          </div>
        ) : null}
      </div>
    </div>
  );
}
