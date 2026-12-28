import { createContext, isValidElement, memo, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import ReactMarkdown, { type Components } from 'react-markdown'
import rehypeSanitize from 'rehype-sanitize'
import remarkGfm from 'remark-gfm'
import { Check, Copy, X } from 'lucide-react'
import { useTranslation } from '../../../i18n.ts'
import { openGlobalContextMenu } from '../../../utils/contextMenu.ts'
import { cn } from '../../../utils/cn.ts'
import Tiptop from '../../Tiptop.tsx'
import { writeClipboardText } from '../../../utils/terminalHelpers.ts'
import { openExternalUrl } from '../../../utils/openExternal.ts'
import { useAIWorkspaceTabContext } from '../aiWorkspaceTabContext.ts'

// 清理 GFM 自动链接中误吞的非 URL 字符
// 1. 硬截断：HTML 定界符/引号/反斜杠，以及中文/全角字符（GFM 自动链接不认全角标点，会把后续中文一起吞掉）
// 2. 不匹配的括号：右括号无左括号 → 截断；左括号无右括号 → 截断
// 3. 尾部标点剥离
// 返回 { cleaned, removed } — removed 是被截断的文本，需作为纯文本插回
function cleanAutolinkUrl(url: string) {
  if (!url) return { cleaned: url, removed: '' }
  let cleaned = url
  let removed = ''
  const hardStop = cleaned.search(/["'<>\\]|[\u3000-\u303F\u3400-\u4DBF\u4E00-\u9FFF\uFF00-\uFFEF]/)
  if (hardStop >= 0) {
    removed = cleaned.slice(hardStop) + removed
    cleaned = cleaned.slice(0, hardStop)
  }
  for (const [open, close] of [['(', ')'], ['[', ']'], ['{', '}']]) {
    const closeIdx = cleaned.indexOf(close)
    if (closeIdx >= 0) {
      const openIdx = cleaned.indexOf(open)
      if (openIdx < 0 || openIdx > closeIdx) {
        removed = cleaned.slice(closeIdx) + removed
        cleaned = cleaned.slice(0, closeIdx)
      }
    } else {
      const openIdx = cleaned.indexOf(open)
      if (openIdx >= 0) {
        removed = cleaned.slice(openIdx) + removed
        cleaned = cleaned.slice(0, openIdx)
      }
    }
  }
  const trailingMatch = cleaned.match(/[.,:!?;]+$/)
  if (trailingMatch) {
    removed = trailingMatch[0] + removed
    cleaned = cleaned.replace(/[.,:!?;]+$/, '')
  }
  return { cleaned, removed }
}

/** remark AST 节点（仅取本插件用到的字段） */
interface MarkdownAstNode {
  type?: string;
  url?: string;
  value?: string;
  children?: MarkdownAstNode[];
}

export function remarkCleanAutolinks() {
  return (tree: MarkdownAstNode) => {
    const walk = (node: MarkdownAstNode) => {
      if (!node.children) return
      const nextChildren: MarkdownAstNode[] = []
      for (const child of node.children) {
        if ((child.type === 'link' || child.type === 'definition') && child.url) {
          // rehype-sanitize 的协议白名单区分大小写。
          child.url = child.url.replace(/^https?(?=:\/\/)/i, (scheme) => scheme.toLowerCase())
        }
        if (child.type === 'link' && /^https?:\/\//.test(child.url || '')) {
          const { cleaned, removed } = cleanAutolinkUrl(child.url || '')
          if (cleaned !== child.url) {
            child.url = cleaned
            if (child.children?.length === 1 && child.children[0].type === 'text') {
              child.children[0].value = cleaned
            }
            nextChildren.push(child)
            if (removed) {
              nextChildren.push({ type: 'text', value: removed })
            }
            continue
          }
        }
        nextChildren.push(child)
      }
      node.children = nextChildren
      node.children.forEach(walk)
    }
    walk(tree)
  }
}

function MarkdownLink({ href, children }: { href?: string; children?: ReactNode }) {
  if (!href || !/^https?:\/\/[^/?#]/i.test(href) || /[\s\\]/.test(href)) return children
  let url: string
  try {
    url = new URL(href).href
  } catch {
    return children
  }

  return (
    <a
      href={url}
      target="_blank"
      rel="noreferrer"
      onClick={(event) => {
        event.preventDefault()
        void openExternalUrl(url)
      }}
      className="text-accent underline underline-offset-[3px]"
    >
      {children}
    </a>
  )
}

// react-markdown v9 移除了 code 组件的 inline prop，用 Context 区分行内/块级代码
const PreContext = createContext(false)

// 代码块内 URL 高亮（remark-gfm 不会在 code/inlineCode 内自动链接）
const CODE_URL_RE = /\bhttps?:\/\/[^\s]+/gi

function renderCodeChildren(children: ReactNode): ReactNode {
  const text = typeof children === 'string' ? children
    : (Array.isArray(children) ? children.map((c) => (typeof c === 'string' ? c : '')).join('')
    : '')
  if (!text) return children
  CODE_URL_RE.lastIndex = 0
  const parts: ReactNode[] = []
  let lastIndex = 0
  let match
  while ((match = CODE_URL_RE.exec(text)) !== null) {
    if (match.index > lastIndex) parts.push(text.slice(lastIndex, match.index))
    const rawUrl = match[0]
    const { cleaned, removed } = cleanAutolinkUrl(rawUrl)
    parts.push(<MarkdownLink key={`code-url-${match.index}`} href={cleaned}>{cleaned}</MarkdownLink>)
    if (removed) parts.push(removed)
    lastIndex = match.index + rawUrl.length
  }
  if (lastIndex < text.length) parts.push(text.slice(lastIndex))
  return parts.length > 0 ? parts : children
}

function getSelectedTextWithinContainer(container: HTMLElement | null) {
  if (!container || typeof window === 'undefined') {
    return ''
  }
  const selection = window.getSelection()
  if (!selection || selection.rangeCount === 0 || selection.isCollapsed) {
    return ''
  }
  const selectedText = selection.toString().trim()
  if (!selectedText) {
    return ''
  }
  const range = selection.getRangeAt(0)
  const startNode = range.startContainer.nodeType === Node.TEXT_NODE ? range.startContainer.parentNode : range.startContainer
  const endNode = range.endContainer.nodeType === Node.TEXT_NODE ? range.endContainer.parentNode : range.endContainer
  if (!startNode || !endNode || !container.contains(startNode) || !container.contains(endNode)) {
    return ''
  }
  return selectedText
}

async function copyTextToClipboard(text: string) {
  const nextText = typeof text === 'string' ? text.trim() : ''
  if (!nextText) {
    return
  }
  try {
    await writeClipboardText(nextText)
  } catch {}
}

// 递归提取 React 节点里的纯文本（代码块复制用）
function extractNodeText(node: ReactNode): string {
  if (node === null || node === undefined || typeof node === 'boolean') {
    return ''
  }
  if (typeof node === 'string' || typeof node === 'number') {
    return String(node)
  }
  if (Array.isArray(node)) {
    return node.map(extractNodeText).join('')
  }
  if (isValidElement<{ children?: ReactNode }>(node)) {
    return extractNodeText(node.props.children)
  }
  return ''
}

function MarkdownCode({ children, className }: { children?: ReactNode; className?: string }) {
  const isBlock = useContext(PreContext)
  const content = renderCodeChildren(children)
  if (!isBlock) {
    return (
      <code
        className="rounded-md bg-[rgba(var(--accent-rgb),0.08)] px-1.5 py-0.5 font-mono text-sm text-primary"
      >
        {content}
      </code>
    )
  }
  return (
    <code className={cn('font-mono text-sm', className)}>
      {content}
    </code>
  )
}

// 代码块外壳：悬浮显示语言标签 + 复制按钮（复制反馈统一为绿勾/红叉约 2 秒）
function MarkdownCodeBlock({ children }: { children?: ReactNode }) {
  const { t } = useTranslation()
  const [copyState, setCopyState] = useState<'idle' | 'success' | 'error'>('idle')
  useEffect(() => {
    if (copyState === 'idle') {
      return undefined
    }
    const timer = window.setTimeout(() => setCopyState('idle'), 2000)
    return () => window.clearTimeout(timer)
  }, [copyState])

  const codeChild = Array.isArray(children) ? children.find((child) => isValidElement(child)) : children
  const codeClassName = isValidElement<{ className?: string }>(codeChild) ? codeChild.props.className || '' : ''
  const language = (codeClassName.match(/language-([\w+#-]+)/)?.[1] || '').trim()
  const codeText = extractNodeText(children).replace(/\n$/, '')
  const copyLabel = copyState === 'success' ? t('已复制') : copyState === 'error' ? t('复制失败') : t('复制')

  const handleCopy = async (event: React.MouseEvent) => {
    event.stopPropagation()
    try {
      await writeClipboardText(codeText)
      setCopyState('success')
    } catch {
      setCopyState('error')
    }
  }

  return (
    <div className="group/code relative mb-3">
      <pre className="overflow-x-auto whitespace-pre-wrap rounded-[var(--radius-md)] border border-line bg-canvas p-3 text-primary [word-break:break-word]">
        <PreContext.Provider value={true}>{children}</PreContext.Provider>
      </pre>
      <div
        className={cn(
          'absolute right-2 top-2 inline-flex items-center gap-1.5 rounded-[var(--radius-sm)] border border-line bg-overlay px-1.5 py-0.5 text-xs shadow-xs transition-opacity duration-[120ms]',
          copyState === 'idle'
            ? 'pointer-events-none opacity-0 group-hover/code:pointer-events-auto group-hover/code:opacity-100 focus-within:pointer-events-auto focus-within:opacity-100'
            : 'opacity-100',
        )}
      >
        {language ? (
          <>
            <span className="select-none font-mono text-tertiary">{language}</span>
            <span aria-hidden="true" className="h-3 w-px bg-line" />
          </>
        ) : null}
        <Tiptop text={copyLabel}>
          <button
            type="button"
            aria-label={copyLabel}
            onClick={handleCopy}
            className={cn(
              'inline-flex cursor-pointer items-center gap-1 border-none bg-transparent p-0 text-xs',
              copyState === 'success' ? 'text-success' : copyState === 'error' ? 'text-danger' : 'text-secondary',
            )}
          >
            {copyState === 'success' ? <Check size={12} /> : copyState === 'error' ? <X size={12} /> : <Copy size={12} />}
            {copyState === 'idle' ? null : <span>{copyLabel}</span>}
          </button>
        </Tiptop>
      </div>
    </div>
  )
}

const markdownComponents: Components = {
  p: ({ children }) => <p className="mb-2.5 whitespace-pre-wrap leading-[1.7] last:mb-0">{children}</p>,
  ul: ({ children }) => <ul className="mb-2.5 pl-5">{children}</ul>,
  ol: ({ children }) => <ol className="mb-2.5 pl-5">{children}</ol>,
  li: ({ children }) => <li className="my-0.5 leading-[1.7]">{children}</li>,
  a: MarkdownLink,
  code: MarkdownCode,
  pre: MarkdownCodeBlock,
  blockquote: ({ children }) => (
    <blockquote
      className="mb-3 border-l-[3px] border-l-[rgba(var(--accent-rgb),0.4)] pb-1 pl-3 pt-1 text-secondary"
    >
      {children}
    </blockquote>
  ),
  h1: ({ children }) => <h1 className="mb-3 text-[22px] leading-[1.35]">{children}</h1>,
  h2: ({ children }) => <h2 className="mb-2.5 text-[17px] leading-[1.4]">{children}</h2>,
  h3: ({ children }) => <h3 className="mb-2 text-[15px] leading-[1.45]">{children}</h3>,
  table: ({ children }) => (
    <div className="mb-3 overflow-x-auto">
      <table className="w-full border-collapse text-sm">{children}</table>
    </div>
  ),
  th: ({ children }) => (
    <th className="border border-line bg-canvas px-2.5 py-2 text-left [word-break:break-word]">
      {children}
    </th>
  ),
  td: ({ children }) => (
    <td className="border border-line px-2.5 py-2 align-top [word-break:break-word]">
      {children}
    </td>
  ),
}

interface AIChatMarkdownProps {
  text?: string
  enableQuoteContextMenu?: boolean
  className?: string
}

function AIChatMarkdown({ text, enableQuoteContextMenu = false, className }: AIChatMarkdownProps) {
  const { t, lang } = useTranslation()
  const { sessionId, terminalId, tabId } = useAIWorkspaceTabContext()
  const containerRef = useRef<HTMLDivElement | null>(null)

  const handleContextMenu = useCallback((event: React.MouseEvent<HTMLDivElement>) => {
    if (!enableQuoteContextMenu || typeof window === 'undefined') {
      return
    }
    event.preventDefault()
    event.stopPropagation()
    const selectedText = getSelectedTextWithinContainer(containerRef.current)
    openGlobalContextMenu({
      x: Number(event.clientX) || 0,
      y: Number(event.clientY) || 0,
      estimatedWidth: 176,
      estimatedHeight: 84,
      items: [
        {
          key: 'copy',
          label: t('复制'),
          shortcut: 'Ctrl+C',
          disabled: !selectedText,
          onSelect: async () => {
            await copyTextToClipboard(selectedText)
          },
        },
        {
          key: 'quote',
          label: t('引用'),
          disabled: !selectedText,
          onSelect: () => {
            if (!selectedText) {
              return
            }
            window.dispatchEvent(new CustomEvent('ai-quote-selection', {
              detail: { text: selectedText, sessionId, terminalId, tabId },
            }))
          },
        },
      ],
    })
  }, [enableQuoteContextMenu, t, lang, sessionId, terminalId, tabId])

  return (
    <div
      ref={containerRef}
      onContextMenu={handleContextMenu}
      className={cn('relative min-w-0 text-base leading-[1.7] [word-break:break-word] text-primary', className)}>
      <ReactMarkdown remarkPlugins={[remarkGfm, remarkCleanAutolinks]} rehypePlugins={[rehypeSanitize]} components={markdownComponents}>
        {text || ''}
      </ReactMarkdown>
    </div>
  )
}

export default memo(AIChatMarkdown)
