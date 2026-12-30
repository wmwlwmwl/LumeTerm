// 会话消息条目引用比较：分组会重建条目对象，但未变化条目的底层消息引用不变。
import type { GroupedConversationEntry } from './conversationTypes.ts';

function sameEntryRefs(a?: unknown[], b?: unknown[]) {
  if (a === b) {
    return true;
  }
  if (!a || !b || a.length !== b.length) {
    return false;
  }
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) {
      return false;
    }
  }
  return true;
}

// 分组每次都会生成新的条目对象，但未变化条目的底层消息引用保持不变；按引用比较才能跳过重渲染。
export function areConversationEntriesEqual(a: GroupedConversationEntry, b: GroupedConversationEntry) {
  if (a === b) {
    return true;
  }
  if (!a || !b || a.type !== b.type) {
    return false;
  }
  switch (a.type) {
    case 'user':
    case 'context-condense':
    case 'reasoning':
      return a.message === (b as typeof a).message;
    case 'assistant-turn': {
      const other = b as typeof a;
      return a.assistant === other.assistant && sameEntryRefs(a.reasoning, other.reasoning) && sameEntryRefs(a.tools, other.tools);
    }
    case 'tool-session':
      return sameEntryRefs(a.tools, (b as typeof a).tools);
    default:
      return false;
  }
}

