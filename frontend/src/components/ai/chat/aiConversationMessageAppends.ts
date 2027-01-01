// 纯逻辑模块：不引入 aiChatLogic/React/桥接，避免测试类型检查拉入整套面板依赖
type MessageLike = { id?: string; [key: string]: unknown };
type ApiMessageLike = { messageId?: string };

export type AIConversationMessageAppend = {
  messages?: MessageLike[];
  apiMessages?: ApiMessageLike[];
};

// 在最新快照上按消息 ID 合并追加消息：不能用旧快照整份覆盖，否则会删掉此后保存的新消息。
export function applyAIConversationMessageAppends<T extends { messages?: MessageLike[]; apiMessages?: ApiMessageLike[] }>(baseSnapshot: T, appends: AIConversationMessageAppend[]): T {
  const existingMessageIds = new Set((baseSnapshot.messages || []).map((message) => message?.id).filter(Boolean));
  const existingApiMessageIds = new Set((baseSnapshot.apiMessages || []).map((message) => message?.messageId).filter(Boolean));
  const appendedMessages: MessageLike[] = [];
  const appendedApiMessages: ApiMessageLike[] = [];
  (appends || []).forEach((append) => {
    (append?.messages || []).forEach((message) => {
      if (!message?.id || existingMessageIds.has(message.id)) {
        return;
      }
      existingMessageIds.add(message.id);
      appendedMessages.push(message);
    });
    (append?.apiMessages || []).forEach((message) => {
      if (!message?.messageId || existingApiMessageIds.has(message.messageId)) {
        return;
      }
      existingApiMessageIds.add(message.messageId);
      appendedApiMessages.push(message);
    });
  });
  if (appendedMessages.length === 0 && appendedApiMessages.length === 0) {
    return baseSnapshot;
  }
  return {
    ...baseSnapshot,
    updatedAt: Date.now(),
    messages: [...(baseSnapshot.messages || []), ...appendedMessages],
    apiMessages: [...(baseSnapshot.apiMessages || []), ...appendedApiMessages],
  } as T;
}
