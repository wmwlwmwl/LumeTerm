import { RotateCcw, Save, Trash2, Eye, EyeOff } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { openExternalUrl } from '../../utils/openExternal.ts'
import { useTranslation } from '../../i18n.ts'
import Tiptop from '../Tiptop.tsx'
import { Switch } from '../ui'
import { handleInputDragSelectAll } from './inputDragSelect.ts'

const defaultConfigText = '{\n  "mcpServers": {}\n}'

/** 内置 Firecrawl 远端 MCP 的服务器名与获取 Key 的官网地址 */
const embeddedFirecrawlServerName = 'firecrawl'
const firecrawlDashboardURL = 'https://www.firecrawl.dev/app'

interface ToggleSwitchProps {
  checked: boolean
  onChange: () => void
  disabled?: boolean
}

function ToggleSwitch({ checked, onChange, disabled = false }: ToggleSwitchProps) {
  return <Switch checked={checked} onChange={disabled ? undefined : onChange} disabled={disabled} />
}

function normalizeErrorMessage(error: unknown) {
  if (error instanceof Error && typeof error.message === 'string' && error.message.trim()) {
    return error.message.trim()
  }
  if (typeof error === 'string' && error.trim()) {
    return error.trim()
  }
  return ''
}

/** MCP 服务器条目（来自 .tsx 父级，字段按需取用） */
interface MCPManagedServer {
  source: string
  name: string
  status?: string
  error?: string
  instructions?: string
  disabled?: boolean
  disabledForPrompts?: boolean
  timeout?: unknown
  tools: Array<{ name: string; alwaysAllow?: boolean; enabledForPrompt?: boolean; description?: string }>
  errorHistory?: Array<{ timestamp?: unknown; message: string }>
}

interface MCPServersViewProps {
  servers?: MCPManagedServer[]
  globalConfigPath?: string
  globalConfigText?: string
  embeddedFirecrawlApiKey?: string
  onSaveEmbeddedFirecrawlApiKey?: (apiKey: string) => Promise<unknown>
  onSaveServer?: (name: string, configText: string) => Promise<unknown>
  onReloadServers?: () => Promise<unknown>
  onDeleteServer?: (name: string) => Promise<unknown>
  onRestartServer?: (name: string, source: string) => Promise<unknown>
  onToggleServer?: (name: string, source: string, enabled: boolean) => Promise<unknown>
  onToggleServerDisabledForPrompts?: (name: string, source: string, disabled: boolean) => Promise<unknown>
  onToggleToolDisabledForPrompts?: (name: string, source: string, toolName: string, disabled: boolean) => Promise<unknown>
  onUpdateServerTimeout?: (name: string, source: string, timeout: number) => Promise<unknown>
}

export default function MCPServersView({
  servers = [],
  globalConfigPath = '',
  globalConfigText = defaultConfigText,
  embeddedFirecrawlApiKey = '',
  onSaveEmbeddedFirecrawlApiKey,
  onSaveServer,
  onReloadServers,
  onDeleteServer,
  onRestartServer,
  onToggleServer,
  onToggleServerDisabledForPrompts,
  onToggleToolDisabledForPrompts,
  onUpdateServerTimeout,
}: MCPServersViewProps) {
  const { t } = useTranslation()
  const [configText, setConfigText] = useState(globalConfigText || defaultConfigText)
  const [saving, setSaving] = useState(false)
  const [reloading, setReloading] = useState(false)
  const [errorText, setErrorText] = useState('')
  const [firecrawlApiKeyDraft, setFirecrawlApiKeyDraft] = useState(embeddedFirecrawlApiKey)

  useEffect(() => {
    setConfigText(globalConfigText || defaultConfigText)
    setErrorText('')
  }, [globalConfigText])

  useEffect(() => {
    setFirecrawlApiKeyDraft(embeddedFirecrawlApiKey)
  }, [embeddedFirecrawlApiKey])

  // 失焦即保存; 后端仅在 Key 真正变化时重启内置 Firecrawl MCP
  const handleFirecrawlApiKeyBlur = async () => {
    const nextApiKey = firecrawlApiKeyDraft.trim()
    if (nextApiKey === embeddedFirecrawlApiKey.trim()) {
      return
    }
    try {
      await onSaveEmbeddedFirecrawlApiKey?.(nextApiKey)
    } catch (error) {
      setErrorText(normalizeErrorMessage(error))
      setFirecrawlApiKeyDraft(embeddedFirecrawlApiKey)
    }
  }

  const sortedServers = useMemo(() => Array.isArray(servers) ? servers : [], [servers])

  const handleSave = async () => {
    setSaving(true)
    setErrorText('')
    try {
      await onSaveServer?.('', configText)
    } catch (error) {
      setErrorText(normalizeErrorMessage(error))
    } finally {
      setSaving(false)
    }
  }

  const handleReload = async () => {
    setReloading(true)
    setErrorText('')
    try {
      await onReloadServers?.()
    } catch (error) {
      setErrorText(normalizeErrorMessage(error))
    } finally {
      setReloading(false)
    }
  }

  return (
    <div className="flex flex-col gap-3.5 min-w-0">
      <div className="flex flex-col gap-1 min-w-0">
        <div className="text-[18px] font-bold text-primary leading-[1.3]">{t('MCP服务器')}</div>
        <div className="text-sm text-tertiary leading-[1.6]">{t('这里直接配置完整的 MCP Json 文件；内置服务器只读，外置服务器可通过下方完整配置统一维护。')}</div>
        {globalConfigPath ? (
          <div className="text-xs text-muted leading-[1.5] break-all">
            {t('外置配置文件')}: <span className="font-mono">{globalConfigPath}</span>
          </div>
        ) : null}
      </div>

      <div className="flex flex-col gap-2 p-3.5 rounded-[var(--radius-md)] bg-canvas border border-line min-w-0">
        <div className="text-primary text-base font-bold">{t('完整MCP Json配置')}</div>
        <textarea
          id="mcp-servers-config"
          name="mcp-servers-config"
          value={configText}
          onChange={(event) => {
            setConfigText(event.target.value)
            if (errorText) {
              setErrorText('')
            }
          }}
          rows={14}
          spellCheck={false}
          className={`w-full resize-y min-h-[260px] p-3 rounded-[var(--radius-sm)] bg-overlay text-primary text-sm leading-[1.65] font-mono outline-none whitespace-pre ${errorText ? 'border border-[rgba(var(--danger-rgb),0.38)]' : 'border border-line'}`}
        />
        {errorText ? (
          <div className="py-2.5 px-3 rounded-[var(--radius-sm)] border border-[rgba(var(--danger-rgb),0.28)] bg-[rgba(var(--danger-rgb),0.08)] text-danger text-sm leading-[1.65] whitespace-pre-wrap break-words">
            <span className="font-bold">{t('错误')}：</span>
            <span>{errorText}</span>
          </div>
        ) : null}
        <div className="flex justify-end gap-2 flex-wrap">
          <button
            type="button"
            onClick={() => void handleReload()}
            disabled={saving || reloading}
            className={`min-h-9 py-1.5 max-w-full inline-flex items-center justify-center gap-1.5 px-3.5 rounded-[var(--radius-sm)] border border-line bg-transparent text-secondary text-base font-bold transition-colors duration-[80ms] ${
              saving || reloading ? 'cursor-not-allowed opacity-70' : 'cursor-pointer'
            }`}
          >
            <RotateCcw size={14} className="shrink-0" />
            <span>{reloading ? t('刷新中...') : t('刷新')}</span>
          </button>
          <button
            type="button"
            onClick={() => void handleSave()}
            disabled={saving || reloading}
            className={`min-h-9 py-1.5 max-w-full inline-flex items-center justify-center gap-1.5 px-3.5 rounded-[var(--radius-sm)] border border-accent-border bg-accent-dim text-accent text-base font-bold transition-colors duration-[80ms] ${
              saving || reloading ? 'cursor-not-allowed opacity-70' : 'cursor-pointer'
            }`}
          >
            <Save size={14} className="shrink-0" />
            <span>{saving ? t('保存中...') : t('保存MCP Json配置')}</span>
          </button>
        </div>
      </div>

      <div className="flex flex-col gap-2.5 min-w-0">
        {sortedServers.length === 0 ? (
          <div className="p-4 rounded-[var(--radius-md)] border border-line bg-canvas text-tertiary text-base leading-[1.7]">
            {t('当前还没有可用的 MCP 服务器。')}
          </div>
        ) : sortedServers.map((server) => {
          const isEmbedded = server.source === 'embedded'
          const canManage = server.source === 'global'
          const canManageToolPrompts = server.source === 'global' || server.source === 'embedded'
          const timeoutValue = Number.isFinite(Number(server.timeout)) ? Number(server.timeout) : 0
          return (
            <div key={`${server.source}-${server.name}`} className="p-3.5 rounded-[var(--radius-md)] border border-line bg-canvas flex flex-col gap-3 min-w-0">
              <div className="flex justify-between gap-3 items-start flex-wrap">
                <div className="min-w-0 flex flex-col gap-1.5 flex-1">
                  <div className="flex items-center gap-2 flex-wrap">
                    <span className="text-primary text-md font-bold break-all">{server.name}</span>
                    <span className={`px-2 py-0.5 rounded-full border border-line text-xs font-bold ${isEmbedded ? 'bg-[rgba(var(--success-rgb),0.08)] text-success' : 'bg-[rgba(var(--accent-rgb),0.08)] text-accent'}`}>
                      {isEmbedded ? t('内置') : t('外置')}
                    </span>
                    <span className={`px-2 py-0.5 rounded-full border border-line text-xs font-bold ${
                      server.status === 'connected'
                        ? 'bg-[rgba(var(--success-rgb),0.08)] text-success'
                        : (server.status === 'connecting'
                          ? 'bg-[rgba(var(--warning-rgb),0.08)] text-warning'
                          : 'bg-[rgba(var(--danger-rgb),0.08)] text-danger')
                    }`}>
                      {t(server.status === 'connected' ? '已连接' : (server.status === 'connecting' ? '连接中...' : '已断开'))}
                    </span>
                  </div>
                  <div className="text-sm text-tertiary leading-[1.6] max-h-40 overflow-y-auto overflow-x-hidden whitespace-pre-wrap break-words pr-1">
                    {server.error ? server.error : server.instructions || t('暂无说明')}
                  </div>
                </div>
                <div className="flex items-center gap-2 flex-wrap">
                  <Tiptop text={t('重启MCP服务器')}>
                    <button
                      type="button"
                      onClick={() => void onRestartServer?.(server.name, server.source)}
                      className="w-8 h-8 inline-flex items-center justify-center rounded-[var(--radius-sm)] border border-line bg-transparent text-secondary cursor-pointer"
                    >
                      <RotateCcw size={14} />
                    </button>
                  </Tiptop>
                  {canManage ? (
                    <>
                      <Tiptop text={server.disabledForPrompts ? t('已从提示词上下文隐藏') : t('允许进入提示词上下文')}>
                        <button
                          type="button"
                          onClick={() => void onToggleServerDisabledForPrompts?.(server.name, server.source, !server.disabledForPrompts)}
                          className={`w-8 h-8 inline-flex items-center justify-center rounded-[var(--radius-sm)] border border-line bg-transparent cursor-pointer ${server.disabledForPrompts ? 'text-accent' : 'text-secondary'}`}
                        >
                          {server.disabledForPrompts ? <EyeOff size={14} /> : <Eye size={14} />}
                        </button>
                      </Tiptop>
                      <ToggleSwitch checked={!server.disabled} onChange={() => void onToggleServer?.(server.name, server.source, !server.disabled)} />
                      <button
                        type="button"
                        onClick={() => void onDeleteServer?.(server.name)}
                        className="w-8 h-8 inline-flex items-center justify-center rounded-[var(--radius-sm)] border border-[rgba(var(--danger-rgb),0.28)] bg-[rgba(var(--danger-rgb),0.08)] text-danger cursor-pointer"
                      >
                        <Trash2 size={14} />
                      </button>
                    </>
                  ) : null}
                </div>
              </div>

              <div className="flex flex-col gap-2 min-w-0">
                <div className="flex items-center gap-2.5 flex-wrap">
                  <span className="text-sm font-bold text-primary">{t('超时时间(秒)')}</span>
                  {canManage ? (
                    <input
                      id="mcp-servers-timeout"
                      name="mcp-servers-timeout"
                      autoComplete="off"
                      type="number"
                      min={0}
                      max={3600}
                      value={String(timeoutValue)}
                      onChange={(event) => void onUpdateServerTimeout?.(server.name, server.source, parseInt(event.target.value || '0', 10) || 0)}
                      onMouseLeave={handleInputDragSelectAll}
                      className="w-[92px] h-8 px-2.5 rounded-[var(--radius-sm)] border border-line bg-overlay text-primary text-sm outline-none"
                    />
                  ) : (
                    <span className="text-sm text-secondary font-mono">{String(timeoutValue)}</span>
                  )}
                </div>

                {server.name === embeddedFirecrawlServerName ? (
                  <div className="flex items-center gap-2.5 flex-wrap">
                    <span className="text-sm font-bold text-primary">{t('API Key')}</span>
                    <input
                      id="mcp-embedded-firecrawl-api-key"
                      name="mcp-embedded-firecrawl-api-key"
                      autoComplete="off"
                      type="text"
                      spellCheck={false}
                      value={firecrawlApiKeyDraft}
                      placeholder={t('输入 Firecrawl API Key')}
                      onChange={(event) => setFirecrawlApiKeyDraft(event.target.value)}
                      onBlur={() => void handleFirecrawlApiKeyBlur()}
                      onMouseLeave={handleInputDragSelectAll}
                      className="flex-1 min-w-[120px] h-8 px-2.5 rounded-[var(--radius-sm)] border border-line bg-overlay text-primary text-sm font-mono outline-none"
                    />
                    <Tiptop text={t('在系统浏览器中打开 Firecrawl 控制台')}>
                      <span
                        role="link"
                        tabIndex={0}
                        onClick={() => { void openExternalUrl(firecrawlDashboardURL) }}
                        onKeyDown={(event) => {
                          if (event.key === 'Enter' || event.key === ' ') {
                            event.preventDefault()
                            void openExternalUrl(firecrawlDashboardURL)
                          }
                        }}
                        className="text-sm font-bold text-accent cursor-pointer select-none"
                      >
                        {t('获取Key')}
                      </span>
                    </Tiptop>
                  </div>
                ) : null}

                <div className="flex flex-col gap-1.5 min-w-0">
                  <div className="text-sm font-bold text-primary">{t('工具列表')}</div>
                  {server.tools.length === 0 ? (
                    <div className="text-sm text-tertiary">{t('暂无工具信息')}</div>
                  ) : (
                    <div className="flex flex-col gap-1.5 min-w-0">
                      {server.tools.map((tool) => (
                        <div key={`${server.name}-${tool.name}`} className="px-3 py-2.5 rounded-[var(--radius-md)] border border-line-subtle bg-overlay flex flex-col gap-1 min-w-0">
                          <div className="flex items-center gap-2 flex-wrap">
                            <span className="text-sm font-bold text-primary font-mono break-all">{tool.name}</span>
                            {tool.alwaysAllow ? (
                              <span className="px-2 py-0.5 rounded-full border border-[rgba(var(--success-rgb),0.28)] bg-[rgba(var(--success-rgb),0.08)] text-success text-xs font-bold">
                                {t('始终允许')}
                              </span>
                            ) : null}
                            {!tool.enabledForPrompt ? (
                              <span className="px-2 py-0.5 rounded-full border border-[rgba(var(--warning-rgb),0.28)] bg-[rgba(var(--warning-rgb),0.08)] text-warning text-xs font-bold">
                                {t('不进提示词')}
                              </span>
                            ) : null}
                            {canManageToolPrompts ? (
                              <div className="ml-auto flex items-center">
                                <Tiptop text={tool.enabledForPrompt !== false ? t('允许进入提示词上下文') : t('已从提示词上下文隐藏')}>
                                  <span>
                                    <ToggleSwitch checked={tool.enabledForPrompt !== false} onChange={() => void onToggleToolDisabledForPrompts?.(server.name, server.source, tool.name, tool.enabledForPrompt !== false)} />
                                  </span>
                                </Tiptop>
                              </div>
                            ) : null}
                          </div>
                          <div className="text-sm text-secondary leading-[1.65] max-h-[120px] overflow-y-auto overflow-x-hidden whitespace-pre-wrap break-words pr-1">
                            {tool.description || t('暂无说明')}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {server.errorHistory && server.errorHistory.length > 0 ? (
                  <div className="flex flex-col gap-1.5 min-w-0">
                    <div className="text-sm font-bold text-primary">{t('日志')}</div>
                    <div className="px-3 py-2.5 rounded-[var(--radius-md)] border border-line-subtle bg-overlay flex flex-col gap-1.5 max-h-[180px] overflow-y-auto min-w-0">
                      {[...server.errorHistory].slice().reverse().map((entry, index) => (
                        <div key={`${server.name}-${entry.timestamp}-${index}`} className="text-sm text-secondary leading-[1.65] whitespace-pre-wrap break-words">
                          {entry.message}
                        </div>
                      ))}
                    </div>
                  </div>
                ) : null}
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
