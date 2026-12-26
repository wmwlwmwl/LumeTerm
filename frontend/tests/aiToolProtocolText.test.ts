import test from 'node:test';
import assert from 'node:assert/strict';
import { isRawAIToolProtocolText } from '../src/components/ai/chat/aiToolProtocolText.ts';

test('识别泄漏进正文的 apply_diff / execute_command 工具协议 XML', () => {
  assert.equal(isRawAIToolProtocolText('<apply_diff>\n<diff>\n<<<<<<< SEARCH\n=======\n>>>>>>> REPLACE</diff>\n</apply_diff>\n</apply_diff>'), true);
  assert.equal(isRawAIToolProtocolText('<execute_command>\n<command>ls</command>\n</execute_command>\n</use_mcp_tool>'), true);
  assert.equal(isRawAIToolProtocolText('<tool_call><list_files><path>/root</path></list_files></tool_call>'), true);
});

test('普通正文和行内提及工具标签不误判', () => {
  assert.equal(isRawAIToolProtocolText('请使用 <apply_diff> 修改文件'), false);
  assert.equal(isRawAIToolProtocolText('普通 Markdown 回答\n\n- 列表项'), false);
  assert.equal(isRawAIToolProtocolText(''), false);
  assert.equal(isRawAIToolProtocolText('   '), false);
});
