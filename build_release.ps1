param(
    # 指定版本号（可带 v 前缀），会同步写入 build/config.yml 及其生成的构建资产、
    # frontend 版本文件；不指定则用 build/config.yml 的 info.version 当前版本
    [string]$Version,
    # 快速模式：跳过 -clean 和 UPX，产物体积偏大，仅用于本地验证打包流程
    [switch]$Fast
)

if ($Version) {
    $version = $Version.Trim() -replace '^[vV]', ''
    if ($version -notmatch '^\d+\.\d+\.\d+$') {
        Write-Error "版本号格式不正确：$Version（应为 1.2.3）"
        exit 1
    }
} else {
    # 版本真源是 build/config.yml
    $configYml = Get-Content "build/config.yml" -Raw
    if ($configYml -match '(?m)^\s{2}version:\s*"([^"]+)"') {
        $version = $Matches[1]
    } else {
        Write-Error "未在 build/config.yml 找到 info.version"
        exit 1
    }
}

if ($Fast) {
    Write-Host "Start LumeTerm fast packaging: V$version (skip clean/upx)" -ForegroundColor Cyan
} else {
    Write-Host "Start LumeTerm packaging process: V$version" -ForegroundColor Cyan
}

$basePath = (Resolve-Path (Join-Path $PSScriptRoot "..\..\..")).Path
$nsisPath = "$basePath\Packaging_Tools\nsis\nsis-3.08"

# 正式模式需要 UPX 压缩便携版，提前检查，避免编译完才发现缺工具
if (-not $Fast -and -not (Get-Command upx -ErrorAction SilentlyContinue)) {
    Write-Error "未找到 upx，请先安装或将其加入 PATH（或使用 -Fast 跳过）"
    exit 1
}

# Sync version to build/config.yml + v3 build assets (Windows exe 版本资源来自
# build/windows/info.json，macOS Info.plist / Linux nfpm.yaml 同样派生自 config.yml)
# 以及 frontend 版本文件。不调用 `wails3 update build-assets`：它会重写模板；
# 这里只做版本字段的定点替换（wails_tools.nsh 随仓库提交）。
$syncVersionScript = Join-Path $env:TEMP "lumeterm-sync-version-$PID.cjs"
@'
const fs = require('fs');
const v = process.argv[2];
function mustReplace(file, pattern, replacement, label) {
  const src = fs.readFileSync(file, 'utf8');
  if (!pattern.test(src)) throw new Error('version field not found: ' + file + ' (' + label + ')');
  fs.writeFileSync(file, src.replace(pattern, replacement));
}
// build/config.yml: 只匹配 info 下缩进两格的 version（顶层 version: '3' 是 schema 版本）
mustReplace('build/config.yml', /^(\s{2}version:\s*")[^"]*(")/m, '$1' + v + '$2', 'info.version');
mustReplace('frontend/src/config.ts', /APP_VERSION\s*=\s*'[^']*'/, 'APP_VERSION = ' + String.fromCharCode(39) + v + String.fromCharCode(39), 'APP_VERSION');
const p = JSON.parse(fs.readFileSync('frontend/package.json', 'utf8'));
p.version = v;
fs.writeFileSync('frontend/package.json', JSON.stringify(p, null, 2) + '\n');
const pl = JSON.parse(fs.readFileSync('frontend/package-lock.json', 'utf8'));
pl.version = v;
if (pl.packages && pl.packages['']) pl.packages[''].version = v;
fs.writeFileSync('frontend/package-lock.json', JSON.stringify(pl, null, 2) + '\n');
const info = JSON.parse(fs.readFileSync('build/windows/info.json', 'utf8'));
info.fixed = info.fixed || {};
info.fixed.file_version = v;
if ('product_version' in info.fixed) info.fixed.product_version = v;
for (const key of Object.keys(info.info || {})) info.info[key].ProductVersion = v;
fs.writeFileSync('build/windows/info.json', JSON.stringify(info, null, '\t') + '\n');
for (const plist of ['build/darwin/Info.plist', 'build/darwin/Info.dev.plist']) {
  mustReplace(plist, /(<key>CFBundleVersion<\/key>\s*<string>)[^<]*(<\/string>)/, '$1' + v + '$2', 'CFBundleVersion');
  mustReplace(plist, /(<key>CFBundleShortVersionString<\/key>\s*<string>)[^<]*(<\/string>)/, '$1' + v + '$2', 'CFBundleShortVersionString');
}
mustReplace('build/linux/nfpm/nfpm.yaml', /^version:\s*"[^"]*"/m, 'version: "' + v + '"', 'nfpm version');
mustReplace('build/windows/wails.exe.manifest', /(<assemblyIdentity[^>]*version=")[^"]*(")/, '$1' + v + '$2', 'manifest version');
mustReplace('build/windows/nsis/wails_tools.nsh', /(!define INFO_PRODUCTVERSION ")[^"]*(")/, '$1' + v + '$2', 'wails_tools version');
console.log('Synced version ' + v + ' to build/config.yml, build assets (info.json/Info.plist/nfpm.yaml/manifest/wails_tools.nsh), config.ts, package.json, package-lock.json');
'@ | Set-Content -Path $syncVersionScript -Encoding UTF8
try {
    node $syncVersionScript "$version"
    $syncExit = $LASTEXITCODE
} finally {
    Remove-Item -Path $syncVersionScript -Force -ErrorAction SilentlyContinue
}
if ($syncExit -ne 0) { Write-Error "版本号同步失败"; exit 1 }

# NSIS (makensis) is only required for the installer; the portable build does not use it
$hasNsis = $null -ne (Get-Command makensis -ErrorAction SilentlyContinue)

# Inject required paths
$env:PATH = "$nsisPath;$env:USERPROFILE\go\bin;" + $env:PATH

# Windows locks running executables, which would make the final Move-Item
# overwrite fail with an obscure error. Fail fast with an actionable hint.
$runningApps = Get-Process -Name "LumeTerm*" -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith((Join-Path $PSScriptRoot "bin"), [System.StringComparison]::OrdinalIgnoreCase) }
if ($runningApps) {
    Write-Error "Detected running LumeTerm instance(s) launched from bin\: $($runningApps.Path -join ', '). Close the app and retry."
    exit 1
}

$mode = if ($hasNsis) { "portable + installer" } else { "portable only (NSIS not found, installer skipped)" }
Write-Host "`n[1/2] Building with Wails v3 ($mode)..." -ForegroundColor Yellow

wails3 task build
if ($LASTEXITCODE -ne 0) { Write-Error "Build failed"; exit 1 }

if ($hasNsis) {
    wails3 task windows:package
    if ($LASTEXITCODE -ne 0) { Write-Error "Package failed"; exit 1 }
} else {
    Write-Warning "makensis not found in PATH - skipping NSIS installer. Install NSIS (e.g. winget install NSIS.NSIS) to build the installer."
}

Write-Host "`n[2/2] Renaming output files..." -ForegroundColor Yellow
New-Item -ItemType Directory -Force -Path "dist" | Out-Null
$portableDest = "dist\LumeTerm-$version-windows-amd64-portable.exe"
$setupDest = "dist\LumeTerm-$version-windows-amd64-installer.exe"

if ($Fast) {
    Move-Item -Path "bin\LumeTerm.exe" -Destination $portableDest -Force
} else {
    # 便携版单独 UPX（--best 与 CI 一致）：安装包内保持未压缩 exe，由 project.nsi 的
    # LZMA solid 压缩，体积更小；压缩的是拷贝出的便携版，不影响已打好的安装包
    Copy-Item -Path "bin\LumeTerm.exe" -Destination $portableDest -Force
    upx --best $portableDest | Out-Null
    if ($LASTEXITCODE -ne 0) { Write-Error "UPX compression failed"; exit 1 }
    Remove-Item -Path "bin\LumeTerm.exe" -Force
}
if ($hasNsis) {
    Move-Item -Path "bin\LumeTerm-amd64-installer.exe" -Destination $setupDest -Force
}

Write-Host "`n==============================================" -ForegroundColor Cyan
Write-Host "  SUCCESS!" -ForegroundColor Green
Write-Host "  Portable:  $portableDest" -ForegroundColor Green
if ($hasNsis) {
    Write-Host "  Installer: $setupDest" -ForegroundColor Green
}
Write-Host "==============================================" -ForegroundColor Cyan
