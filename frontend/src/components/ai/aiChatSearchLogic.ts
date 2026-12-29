// AI 对话搜索文本提取与摘要片段（纯函数，从 aiChatLogic.ts 拆出）
import type { AIMessage } from './aiChatLogic.ts'

export function normalizeAIConversationSearchQuery(value: unknown) {
  return String(value || '').trim().replace(/\s+/g, ' ')
}

export function extractAIConversationSearchText(message: AIMessage) {
  const kind = typeof message?.kind === 'string' ? message.kind.trim() : ''
  if (kind === 'followup') {
    const parts = []
    const question = typeof message?.question === 'string' ? message.question.trim() : ''
    if (question) {
      parts.push(question)
    }
    const rawQuestions = message?.questions
    const questions = Array.isArray(rawQuestions) ? rawQuestions : []
    questions.forEach((item) => {
      const title = typeof item?.text === 'string' ? item.text.trim() : ''
      if (title) {
        parts.push(title)
      }
      const rawOptions = item?.options
      const options = Array.isArray(rawOptions) ? rawOptions : []
      options.forEach((option) => {
        const answer = typeof option?.answer === 'string' ? option.answer.trim() : ''
        if (answer) {
          parts.push(answer)
        }
      })
    })
    const rawSuggestions = message?.suggestions
    const suggestions = Array.isArray(rawSuggestions)
      ? rawSuggestions.filter((item) => typeof item === 'string' && item.trim()).map((item) => item.trim())
      : []
    parts.push(...suggestions)
    return parts.join('\n\n').trim()
  }
  if (kind === 'completion') {
    const parts = []
    const summary = typeof message?.summary === 'string' ? message.summary.trim() : ''
    const result = typeof message?.result === 'string' ? message.result.trim() : ''
    const title = typeof message?.title === 'string' ? message.title.trim() : ''
    if (summary) {
      parts.push(summary)
    }
    if (result) {
      parts.push(result)
    }
    if (parts.length === 0 && title) {
      parts.push(title)
    }
    return parts.join('\n\n').trim()
  }
  if (kind !== 'user' && kind !== 'assistant') {
    return ''
  }
  const primary = typeof message?.text === 'string' ? message.text.replace(/▍$/u, '').trim() : ''
  const fallback = typeof message?.summary === 'string' ? message.summary.trim() : ''
  return primary || fallback
}

export function buildAIConversationSearchSnippet(text: unknown, query: unknown) {
  const normalizedText = String(text || '').trim()
  const normalizedQuery = normalizeAIConversationSearchQuery(query)
  if (!normalizedText) {
    return ''
  }
  if (!normalizedQuery) {
    const runes = Array.from(normalizedText)
    return runes.length <= 72 ? normalizedText : `${runes.slice(0, 72).join('')}…`
  }
  const lowerText = normalizedText.toLowerCase()
  const lowerQuery = normalizedQuery.toLowerCase()
  const matchIndex = lowerText.indexOf(lowerQuery)
  if (matchIndex < 0) {
    const runes = Array.from(normalizedText)
    return runes.length <= 72 ? normalizedText : `${runes.slice(0, 72).join('')}…`
  }
  const prefixRuneCount = Array.from(normalizedText.slice(0, matchIndex)).length
  const queryRuneCount = Array.from(normalizedText.slice(matchIndex, matchIndex + normalizedQuery.length)).length
  const runes = Array.from(normalizedText)
  const start = Math.max(0, prefixRuneCount - 24)
  const end = Math.min(runes.length, prefixRuneCount + queryRuneCount + 36)
  let snippet = runes.slice(start, end).join('')
  if (start > 0) {
    snippet = `…${snippet}`
  }
  if (end < runes.length) {
    snippet = `${snippet}…`
  }
  return snippet
}
