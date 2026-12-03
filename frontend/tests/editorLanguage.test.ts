// 内置编辑器语言映射回归用例：替换 CodeMirror 后，路径 → Monaco 语言 id 需保持/增强原识别能力。
import test from 'node:test';
import assert from 'node:assert/strict';
import { resolveLanguageFromPath } from '../src/utils/editorLanguage.ts';

test('常见扩展名映射到 Monaco 语言 id', () => {
  assert.equal(resolveLanguageFromPath('/www/app/index.php'), 'php');
  assert.equal(resolveLanguageFromPath('/etc/nginx/nginx.conf'), 'nginx');
  assert.equal(resolveLanguageFromPath('C:\\repo\\main.go'), 'go');
  assert.equal(resolveLanguageFromPath('/app/src/App.tsx'), 'typescript');
  assert.equal(resolveLanguageFromPath('/app/types/index.d.ts'), 'typescript');
  assert.equal(resolveLanguageFromPath('/app/a.sh'), 'shell');
  assert.equal(resolveLanguageFromPath('/app/a.yaml'), 'yaml');
  assert.equal(resolveLanguageFromPath('/app/a.toml'), 'ini');
});

test('特殊文件名与无扩展名', () => {
  assert.equal(resolveLanguageFromPath('/srv/Dockerfile'), 'dockerfile');
  assert.equal(resolveLanguageFromPath('/srv/dockerfile.prod'), 'dockerfile');
  assert.equal(resolveLanguageFromPath('/etc/apt/sources.list'), 'debian-sources');
  assert.equal(resolveLanguageFromPath('/etc/yum.repos.d/centos.repo'), 'ini');
  assert.equal(resolveLanguageFromPath('/srv/CMakeLists.txt'), 'plaintext');
  assert.equal(resolveLanguageFromPath('/srv/Makefile'), 'plaintext');
  assert.equal(resolveLanguageFromPath('/srv/README'), 'plaintext');
});

test('nginx 站点配置识别', () => {
  assert.equal(resolveLanguageFromPath('/etc/nginx/conf.d/site.conf'), 'nginx');
  assert.equal(resolveLanguageFromPath('/etc/nginx/sites-available/default'), 'plaintext');
  assert.equal(resolveLanguageFromPath('/etc/nginx/sites-available/a.conf'), 'nginx');
  assert.equal(resolveLanguageFromPath('/etc/nginx/sites-enabled/b.vhost'), 'nginx');
  assert.equal(resolveLanguageFromPath('/srv/app/conf/app.conf'), 'ini');
});

test('新增语言覆盖 webftp 常用类型', () => {
  assert.equal(resolveLanguageFromPath('/srv/a.lua'), 'lua');
  assert.equal(resolveLanguageFromPath('/srv/a.pl'), 'perl');
  assert.equal(resolveLanguageFromPath('/srv/a.pm'), 'perl');
  assert.equal(resolveLanguageFromPath('/srv/a.r'), 'r');
  assert.equal(resolveLanguageFromPath('/srv/a.vbs'), 'vb');
  assert.equal(resolveLanguageFromPath('/srv/a.sv'), 'systemverilog');
  assert.equal(resolveLanguageFromPath('/srv/a.v'), 'verilog');
  assert.equal(resolveLanguageFromPath('/srv/a.proto'), 'proto');
  assert.equal(resolveLanguageFromPath('/srv/a.m'), 'objective-c');
});
