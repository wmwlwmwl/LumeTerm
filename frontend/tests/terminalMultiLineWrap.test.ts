// 独立子 Shell 执行（多行包裹）回归用例。
//
// 背景：包裹曾用 `bash <<'EOF'`，脚本 stdin 变成 heredoc 而不是终端，
// 交互式菜单脚本的 read 立刻拿到 EOF，无限刷「无效的选择」；
// 且剪贴板尾部换行的单行命令会被误判为多行，一并走进这条路径。
import test from 'node:test';
import assert from 'node:assert/strict';
import { buildWrappedMultiLineCommand } from '../src/utils/terminalHelpers.ts';

test('多行包裹使用 bash -c，stdin 仍接终端', () => {
  const wrapped = buildWrappedMultiLineCommand('echo one\necho two');
  assert.equal(wrapped, "bash -c 'echo one\necho two'\n");
  assert.ok(!wrapped.includes('<<'), '不得用 heredoc 占用 stdin');
});

test('多行包裹转义单引号', () => {
  const wrapped = buildWrappedMultiLineCommand("echo 'hi'");
  assert.equal(wrapped, "bash -c 'echo '\\''hi'\\'''\n");
});
