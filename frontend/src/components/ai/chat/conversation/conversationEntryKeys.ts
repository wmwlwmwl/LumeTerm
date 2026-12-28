import type { GroupedConversationEntry } from './conversationTypes.ts';

export function getEntryKey(entry: GroupedConversationEntry, index: number) {
  if (entry?.id) {
    return entry.id;
  }
  if (entry?.type === 'assistant-turn') {
    return entry.turnId || entry.assistant?.id || `assistant-${index}`;
  }
  if (entry?.type === 'user') {
    return entry.message?.id || `user-${index}`;
  }
  if (entry?.type === 'reasoning') {
    return entry.message?.id || `reasoning-${index}`;
  }
  return `entry-${index}`;
}

export function collectNewEntryKeys(entries: GroupedConversationEntry[], seenKeys: ReadonlySet<string>) {
  const fresh = new Set<string>();
  entries.forEach((entry, index) => {
    const key = getEntryKey(entry, index);
    if (!seenKeys.has(key)) {
      fresh.add(key);
    }
  });
  return [...fresh];
}

export function getAIChatMessageEntryAnimationClass(entry: GroupedConversationEntry, shouldAnimate = true) {
  if (!shouldAnimate) {
    return '';
  }
  if (entry?.type === 'user') {
    return 'animate-[ai-chat-msg-enter-right_320ms_cubic-bezier(0.16,1,0.3,1)_both]';
  }
  return 'animate-[ai-chat-msg-enter-left_320ms_cubic-bezier(0.16,1,0.3,1)_both]';
}
