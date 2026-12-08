export interface TooltipSize {
  width: number;
  height: number;
}

export interface TooltipAnchor extends TooltipSize {
  left: number;
  top: number;
}

/** 计算锚定在按钮上的固定提示位置（坐标相对编辑器容器），下方放不下时翻到上方 */
export function computeTooltipPosition(
  host: TooltipSize,
  anchor: TooltipAnchor,
  tooltip: TooltipSize,
  gap = 6,
  margin = 4,
) {
  const maxLeft = Math.max(margin, host.width - tooltip.width - margin);
  const left = Math.min(Math.max(margin, anchor.left + anchor.width / 2 - tooltip.width / 2), maxLeft);
  let top = anchor.top + anchor.height + gap;
  if (top + tooltip.height > host.height - margin) {
    top = anchor.top - tooltip.height - gap;
  }
  top = Math.min(Math.max(margin, top), Math.max(margin, host.height - tooltip.height - margin));
  return { left: Math.round(left), top: Math.round(top) };
}
