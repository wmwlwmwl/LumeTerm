import type { BigScreenTarget } from './bigScreenTypes.ts';

/** 合并选中集合：从未见过的服务器自动上屏；已选中的服务器断开重连后保留 */
export const mergeBigScreenSelection = (
  prev: Set<string>,
  targets: BigScreenTarget[],
  seen: Set<string>,
): Set<string> => {
  const next = new Set(prev);
  targets.forEach((target) => {
    if (!seen.has(target.serverId)) next.add(target.serverId);
  });
  return next.size === prev.size ? prev : next;
};
