const RAW_TOOL_NAMES = [
  'tool_call',
  'list_connected_sessions',
  'list_terminals',
  'get_work_path',
  'list_files',
  'read_file',
  'write_to_file',
  'transfer_batch',
  'transfer_list',
  'execute_command',
  'theme_tool',
  'ask_followup_question',
  'attempt_completion',
  'search_replace',
  'apply_diff',
  'live_search',
  'use_mcp_tool',
  'access_mcp_resource',
];

const RAW_TOOL_OPEN_TAG_RE = new RegExp(`^\\s*<(${RAW_TOOL_NAMES.join('|')})>`);
const RAW_TOOL_CLOSING_TAG_RE = new RegExp(`</(${RAW_TOOL_NAMES.join('|')})>`);

/** 模型把工具协议 XML 泄漏进正文时，按原始代码块展示，避免被 Markdown 当成标题/嵌套引用 */
export function isRawAIToolProtocolText(text: string) {
  const trimmed = typeof text === 'string' ? text.trim() : '';
  if (!trimmed) {
    return false;
  }
  return RAW_TOOL_OPEN_TAG_RE.test(trimmed) && (trimmed.includes('\n') || RAW_TOOL_CLOSING_TAG_RE.test(trimmed));
}
