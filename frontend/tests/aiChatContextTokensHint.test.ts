import assert from 'node:assert/strict'
import test from 'node:test'
import { buildAIChatContextProfileKey, buildAIChatMCPPromptSignature, resolveAIChatContextProfileKey, resolveAIChatContextTokensHint } from '../src/components/ai/aiChatContextTokensHint.ts'

const provider = {
  id: 'provider-1',
  provider: 'Compatible',
  model: 'model-a',
  systemPromptAppend: '',
  systemPromptPresetId: '',
}

const profileKey = buildAIChatContextProfileKey(provider)

const ledger = (overrides: Record<string, unknown> = {}) => ({
  systemRawTokens: 400,
  entries: new Map([['api-user-1', 300], ['api-assistant-1', 300]]),
  profileKey,
  ...overrides,
})

test('上下文提示按账本求和并包含本次新增消息的保守上界', () => {
  const options = { ledger: ledger(), expectedProfileKey: profileKey, requiredMessageIds: ['api-user-1', 'api-assistant-1'] }
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'a'.repeat(100), 0, options), 1000 + 500 + 64)
  assert.equal(resolveAIChatContextTokensHint('conv-1', '', 0, options), 1064)
})

test('上下文提示在账本缺失、历史未覆盖、模型不匹配或含图片时退回精确检查', () => {
  const base = { expectedProfileKey: profileKey, requiredMessageIds: ['api-user-1', 'api-assistant-1'] }
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'hello', 0, { ...base, ledger: null }), undefined)
  assert.equal(resolveAIChatContextTokensHint('', 'hello', 0, { ...base, ledger: ledger() }), undefined)
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'hello', 0, { ...base, ledger: ledger({ profileKey: 'other-model' }) }), undefined)
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'hello', 0, { ...base, requiredMessageIds: ['api-user-1', 'api-missing'], ledger: ledger() }), undefined)
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'hello', 0, { ...base, requiredMessageIds: [''], ledger: ledger() }), undefined)
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'hello', 1, { ...base, ledger: ledger() }), undefined)
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'hello', 0, { ...base, expectedProfileKey: '', ledger: ledger() }), undefined)
  assert.equal(resolveAIChatContextTokensHint('conv-1', 'hello', 0, { ...base, ledger: ledger({ systemRawTokens: 0 }) }), undefined)
})

test('供应商配置键包含身份、协议、模型与系统提示配置', () => {
  assert.equal(resolveAIChatContextProfileKey('provider-1', [provider]), profileKey)
  assert.equal(resolveAIChatContextProfileKey('missing', [provider]), '')
  assert.notEqual(buildAIChatContextProfileKey({ ...provider, model: 'model-b' }), profileKey)
  assert.notEqual(buildAIChatContextProfileKey({ ...provider, provider: 'Responses' }), profileKey)
  assert.notEqual(buildAIChatContextProfileKey({ ...provider, systemPromptAppend: 'extra' }), profileKey)
  assert.notEqual(buildAIChatContextProfileKey({ ...provider, systemPromptPresetId: 'preset-1' }), profileKey)
  assert.notEqual(buildAIChatContextProfileKey({ ...provider, webSearchEnabled: true }), profileKey)
})

test('MCP 提示签名覆盖启停、连接、提示可见性与工具定义变化', () => {
  const baseServer = {
    name: 'fs',
    source: 'global',
    status: 'connected',
    disabled: false,
    disabledForPrompts: false,
    instructions: 'read files',
    config: JSON.stringify({ type: 'stdio', command: 'npx', args: ['-y', 'server-fs'] }),
    resources: [],
    resourceTemplates: [],
    tools: [{ name: 'read', description: 'read file', inputSchema: { type: 'object' }, enabledForPrompt: true }],
  }
  const base = buildAIChatMCPPromptSignature([baseServer])
  assert.equal(buildAIChatMCPPromptSignature([{ ...baseServer }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([{ ...baseServer, disabled: true }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([{ ...baseServer, status: 'disconnected' }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([{ ...baseServer, disabledForPrompts: true }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([{ ...baseServer, tools: [{ ...baseServer.tools[0], enabledForPrompt: false }] }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([{ ...baseServer, tools: [{ ...baseServer.tools[0], description: 'changed' }] }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([{ ...baseServer, tools: [{ ...baseServer.tools[0], inputSchema: { type: 'object', properties: {} } }] }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([baseServer, { ...baseServer, name: 'git' }]), base)
  assert.notEqual(buildAIChatMCPPromptSignature([{ ...baseServer, config: JSON.stringify({ type: 'stdio', command: 'npx', args: ['-y', 'server-fs-extra'] }) }]), base)
  assert.equal(buildAIChatMCPPromptSignature([{ ...baseServer, config: JSON.stringify({ type: 'stdio', command: 'npx', args: ['-y', 'server-fs'], env: { DEBUG: '1' } }) }]), base)
})
