import assert from 'node:assert/strict'
import test from 'node:test'
import {
  buildGitDiffCommand,
  createEmptyRepoState,
  getGitCommitActionMode,
  getGitFilePaths,
  getPrimaryStatus,
  getStatusClass,
  isStagedFile,
  isUnstagedFile,
  joinRemoteRepositoryPath,
  normalizeGitStatusPath,
  normalizeRepositoryPaths,
  parseGitConfigTemplateOutput,
  parseGitLogs,
  parseStatusOutput,
  resolveRemoteGitTemplatePath,
} from '../src/components/probe/git/gitRepositoryModel.ts'

test('parseStatusOutput 解析普通、重命名、带引号路径和空格路径', () => {
  const result = parseStatusOutput([
    'M  src/app.ts',
    'R  old.ts -> "new name.ts"',
    '?? "dir/\\"quoted\\".ts"',
    ' M file with space',
    '',
  ].join('\n'))
  assert.deepEqual(result, [
    { status: 'M ', file: 'src/app.ts', paths: ['src/app.ts'] },
    { status: 'R ', file: 'old.ts -> new name.ts', paths: ['old.ts', 'new name.ts'] },
    { status: '??', file: 'dir/"quoted".ts', paths: ['dir/"quoted".ts'] },
    { status: ' M', file: 'file with space', paths: ['file with space'] },
  ])
  assert.deepEqual(parseStatusOutput(''), [])
})

test('parseGitLogs 解析提交头与文件列表并忽略无效行', () => {
  const hashA = 'a'.repeat(40)
  const hashB = 'b'.repeat(40)
  const output = [
    `${hashA}\x1fa1b2c3d\x1fAlice\x1f2026-01-01 10:00\x1ffirst commit`,
    'M\tsrc/a.ts',
    'R100\told.ts\tnew.ts',
    'invalid line',
    `${hashB}\x1fb2c3d4e\x1fBob\x1f2026-01-02 11:30\x1fsecond commit`,
    'A\tdocs/b.md',
  ].join('\n')
  assert.deepEqual(parseGitLogs(output), [
    {
      hash: hashA,
      shortHash: 'a1b2c3d',
      author: 'Alice',
      date: '2026-01-01 10:00',
      subject: 'first commit',
      files: [
        { status: 'M', file: 'src/a.ts' },
        { status: 'R100', file: 'new.ts' },
      ],
    },
    {
      hash: hashB,
      shortHash: 'b2c3d4e',
      author: 'Bob',
      date: '2026-01-02 11:30',
      subject: 'second commit',
      files: [{ status: 'A', file: 'docs/b.md' }],
    },
  ])
  assert.deepEqual(parseGitLogs(''), [])
})

test('buildGitDiffCommand 生成 staged/unstaged/commit 命令并转义参数', () => {
  assert.equal(
    buildGitDiffCommand('/repo', 'staged', []),
    "git -C '/repo' -c core.quotePath=false 'diff' '--cached' '--patch' '--find-renames' '--find-copies' '--binary'",
  )
  assert.equal(
    buildGitDiffCommand('/repo path', 'unstaged', ['a b.ts', "it's.ts"]),
    "git -C '/repo path' -c core.quotePath=false 'diff' '--patch' '--find-renames' '--find-copies' '--binary' '--' 'a b.ts' 'it'\\''s.ts'",
  )
  assert.equal(
    buildGitDiffCommand('/repo', 'commit', ['src/a.ts'], 'abc123'),
    "git -C '/repo' -c core.quotePath=false 'show' '--format=fuller' '--patch' '--find-renames' '--find-copies' '--binary' 'abc123' '--' 'src/a.ts'",
  )
})

test('路径辅助函数规范化去重并解析模板与远端路径', () => {
  assert.deepEqual(normalizeRepositoryPaths([' /a ', '/a', '', 42, '/b', '/b']), ['/a', '/b'])
  assert.deepEqual(normalizeRepositoryPaths(null), [])
  assert.equal(normalizeGitStatusPath(' "a\\\\b" '), 'a\\b')
  assert.equal(normalizeGitStatusPath('"a\\"b"'), 'a"b')
  assert.deepEqual(getGitFilePaths({ status: 'R ', file: 'old -> new', paths: ['old', 'new', 'old'] }), ['old', 'new'])
  assert.equal(joinRemoteRepositoryPath('/repo/', '/src/a.ts'), '/repo/src/a.ts')
  assert.deepEqual(parseGitConfigTemplateOutput('file:/path/repo/.git/config\t../templates/header'), {
    origin: '/path/repo/.git/config',
    template: '../templates/header',
  })
  assert.deepEqual(parseGitConfigTemplateOutput('file:/path/repo/.git/config'), {
    origin: '',
    template: 'file:/path/repo/.git/config',
  })
  assert.equal(resolveRemoteGitTemplatePath('/templates/header', '/repo/.git/config', '/repo'), '/templates/header')
  assert.equal(resolveRemoteGitTemplatePath('../templates/header', '/repo/.git/config', '/repo'), '/templates/header')
  assert.equal(resolveRemoteGitTemplatePath('templates/header', '/srv/repo.git', '/srv/repo'), '/srv/templates/header')
  assert.equal(resolveRemoteGitTemplatePath('', '/repo/.git/config', '/repo'), '')
})

test('状态辅助函数判断提交模式与文件状态', () => {
  assert.equal(getPrimaryStatus(' M'), 'M')
  assert.equal(getPrimaryStatus('??'), '?')
  assert.equal(getPrimaryStatus('A '), 'A')
  assert.equal(getStatusClass('??'), 'text-warning')
  assert.equal(getStatusClass(' D'), 'text-danger')
  assert.equal(getStatusClass('A '), 'text-success')
  assert.equal(getStatusClass(' M'), 'text-warning')
  assert.equal(getStatusClass(''), 'text-tertiary')
  assert.equal(isStagedFile({ status: 'M ', file: 'a' }), true)
  assert.equal(isStagedFile({ status: ' M', file: 'a' }), false)
  assert.equal(isStagedFile({ status: '??', file: 'a' }), false)
  assert.equal(isUnstagedFile({ status: ' M', file: 'a' }), true)
  assert.equal(isUnstagedFile({ status: 'M ', file: 'a' }), false)
  assert.equal(isUnstagedFile({ status: '??', file: 'a' }), true)

  const base = createEmptyRepoState()
  assert.equal(getGitCommitActionMode({ ...base, files: [{ status: 'M ', file: 'a' }] }, false), 'staged')
  assert.equal(getGitCommitActionMode({ ...base, files: [{ status: ' M', file: 'a' }] }, false), 'autostage')
  assert.equal(getGitCommitActionMode(base, false), 'disabled')
  assert.equal(getGitCommitActionMode({ ...base, files: [{ status: 'M ', file: 'a' }] }, true), 'disabled')
  assert.equal(getGitCommitActionMode({ ...base, hasRemote: true, upstreamName: 'origin/main', files: [{ status: 'M ', file: 'a' }] }, true), 'staged')
})
