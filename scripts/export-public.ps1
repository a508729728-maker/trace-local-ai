#Requires -Version 5.1
<#
.SYNOPSIS
    导出可公开的源码树（白名单模式）。

.DESCRIPTION
    - 只复制白名单内的源码/资源，默认排除插件私有目录、内部文档、截图、数据库和二进制。
    - 导出目录内强制校验不含 plugins_private，并执行 go build ./...。
    - 内置基础敏感信息扫描；建议再配合 gitleaks 做全历史扫描。

.EXAMPLE
    .\scripts\export-public.ps1
    .\scripts\export-public.ps1 -OutDir ..\trace-public -Force
    .\scripts\export-public.ps1 -Edition cn -IncludeChineseDocs
#>
[CmdletBinding()]
param(
    [string]$OutDir = "",
    [ValidateSet('en', 'cn')]
    [string]$Edition = 'en',
    [switch]$Force,
    [switch]$SkipBuild,
    [switch]$SkipSecretScan,
    [switch]$IncludeChineseDocs,
    [switch]$NoFrontendDist
)

$ErrorActionPreference = "Stop"
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path

if (-not $OutDir) {
    $OutDir = Join-Path (Split-Path $repoRoot -Parent) "trace-public-export"
}
$OutDir = [System.IO.Path]::GetFullPath($OutDir)

if (Test-Path -LiteralPath $OutDir) {
    if (-not $Force) {
        throw "输出目录已存在：$OutDir（确认覆盖请加 -Force）"
    }
    Remove-Item -LiteralPath $OutDir -Recurse -Force
}
New-Item -ItemType Directory -Path $OutDir | Out-Null

function Write-Step([string]$Message) {
    Write-Host ""
    Write-Host "=== $Message ===" -ForegroundColor Cyan
}

Write-Step "收集文件清单"

$tracked = @(git -C $repoRoot -c core.quotepath=false ls-files)
$untracked = @(git -C $repoRoot -c core.quotepath=false ls-files -o --exclude-standard)
$all = @(($tracked + $untracked) | Sort-Object -Unique)

$includePatterns = @(
    '^(go\.mod|go\.sum|main\.go|single_instance\.go|single_instance_pipe\.go|test_mode\.go|test_mode_stub\.go|LICENSE|NOTICE|README\.md|README\.en-US\.md|VERSION|app\.manifest|wails\.json|\.gitignore)$',
    '^internal/',
    '^pkg/',
    '^examples/',
    '^frontend/',
    '^frontend-nav/',
    '^cmd/',
    '^build/',
    '^msix/',
    '^scripts/',
    '^img/',
    '^tests/',
    '^\.github/',
    '^CHANGELOG\.en-US\.md$',
    '^CHANGELOG_ARCHIVE\.en-US\.md$'
)
if ($IncludeChineseDocs) {
    $includePatterns += '^CHANGELOG\.md$'
    $includePatterns += '^CHANGELOG_ARCHIVE\.md$'
}

$excludePatterns = @(
    '^plugins_private/',
    '^docs/',
    '^\.trae/',
    '^release',
    '^staging/',
    '^plugins/',
    '^logs/',
    '^data/',
    '(^|/)node_modules/',
    '(^|/)testdata/',
    '\.(exe|dll|onnx|db|log|zip|7z|msi|msixbundle)$',
    '^onnxruntime\.dll$',
    '^p[0-9a-z]+\.png$',
    '^s[0-9]+\.png$',
    '^internal/search/.*\.db$',
    '^package-lock\.json$',
    '^build-release.*\.bat$'
)
if (-not $IncludeChineseDocs) {
    $excludePatterns += '^CHANGELOG\.md$'
    $excludePatterns += '^CHANGELOG_ARCHIVE\.md$'
}
if ($Edition -eq 'en') {
    $excludePatterns += '^README\.md$'
}

$selected = New-Object System.Collections.Generic.List[string]
foreach ($path in $all) {
    $matched = $false
    foreach ($pattern in $includePatterns) {
        if ($path -match $pattern) { $matched = $true; break }
    }
    if (-not $matched) { continue }

    $skip = $false
    foreach ($pattern in $excludePatterns) {
        if ($path -match $pattern) { $skip = $true; break }
    }
    if ($skip) { continue }

    if (-not (Test-Path -LiteralPath (Join-Path $repoRoot $path))) { continue }
    $selected.Add($path)
}

Write-Step "复制文件"
$totalBytes = 0L
foreach ($path in $selected) {
    $src = Join-Path $repoRoot $path
    $dst = Join-Path $OutDir $path
    $dstDir = Split-Path $dst -Parent
    if (-not (Test-Path -LiteralPath $dstDir)) {
        New-Item -ItemType Directory -Path $dstDir -Force | Out-Null
    }
    Copy-Item -LiteralPath $src -Destination $dst -Force
    $totalBytes += (Get-Item -LiteralPath $src).Length
}

# frontend/dist 是构建产物且被 .gitignore 排除，复制一份用于离线构建验证
if (-not $NoFrontendDist -and (Test-Path -LiteralPath (Join-Path $repoRoot "frontend\dist"))) {
    $distDst = Join-Path $OutDir "frontend\dist"
    New-Item -ItemType Directory -Path $distDst -Force | Out-Null
    Copy-Item -Path (Join-Path $repoRoot "frontend\dist\*") -Destination $distDst -Recurse -Force
}

# GitHub 海外版使用英文 README 作为仓库首页
if ($Edition -eq 'en') {
    $enReadme = Join-Path $repoRoot "README.en-US.md"
    if (Test-Path -LiteralPath $enReadme) {
        Copy-Item -LiteralPath $enReadme -Destination (Join-Path $OutDir "README.md") -Force
    }
}

Write-Host ("文件数：{0}" -f $selected.Count)
Write-Host ("源码大小：{0} MB" -f [math]::Round($totalBytes / 1MB, 2))

Write-Step "校验公开树隔离"
if (Test-Path -LiteralPath (Join-Path $OutDir "plugins_private")) {
    throw "导出目录仍包含 plugins_private"
}

$leaks = Get-ChildItem -Path $OutDir -Recurse -File -Filter *.go |
    Select-String -Pattern 'plugins_private' -SimpleMatch
if ($leaks) {
    $leaks | Select-Object -First 10 | ForEach-Object {
        Write-Host ("{0}: {1}" -f $_.Path, $_.Line.Trim())
    }
    throw "公开树中仍有 plugins_private 引用"
}
Write-Host "隔离校验通过：无 plugins_private 目录与引用" -ForegroundColor Green

if (-not $SkipBuild) {
    Write-Step "编译验证 go build ./..."
    Push-Location $OutDir
    try {
        go build ./...
        $buildExit = $LASTEXITCODE
    }
    finally {
        Pop-Location
    }
    if ($buildExit -ne 0) {
        throw "导出树编译失败（exit=$buildExit）"
    }
    Write-Host "编译通过" -ForegroundColor Green
}

if (-not $SkipSecretScan) {
    Write-Step "基础敏感信息扫描"
    $secretPatterns = @(
        'sk-[A-Za-z0-9]{20,}',
        'ghp_[A-Za-z0-9]{20,}',
        'AKIA[0-9A-Z]{16}',
        '-----BEGIN (RSA |OPENSSH )?PRIVATE KEY-----',
        '(?i)(?<![A-Za-z0-9_])(password|passwd|secret|api[_-]?key)\s*[:=]\s*["''][^"'']{8,}'
    )
    $binaryExtensions = '\.(png|jpg|jpeg|gif|ico|woff2?|ttf|eot|mp4|zip|exe|dll|onnx|db)$'
    $hits = @()

    foreach ($file in (Get-ChildItem -Path $OutDir -Recurse -File)) {
        if ($file.Length -gt 2MB) { continue }
        if ($file.Extension -match $binaryExtensions) { continue }
        $text = Get-Content -LiteralPath $file.FullName -Raw -ErrorAction SilentlyContinue
        if (-not $text) { continue }
        foreach ($pattern in $secretPatterns) {
            $found = Select-String -LiteralPath $file.FullName -Pattern $pattern -AllMatches -ErrorAction SilentlyContinue
            if ($found) {
                foreach ($match in ($found | Select-Object -First 2)) {
                    $hits += ("{0}:{1}: {2}" -f $file.FullName, $match.LineNumber, $match.Line.Trim())
                }
                break
            }
        }
    }

    if ($hits.Count -gt 0) {
        $hits | Select-Object -First 20 | ForEach-Object { Write-Host ("HIT: {0}" -f $_) -ForegroundColor Red }
        throw "发现疑似敏感信息，请人工确认后再导出"
    }
    Write-Host "基础扫描通过（建议再跑 gitleaks/trufflehog 全历史扫描）" -ForegroundColor Green
}

Write-Step "完成"
Write-Host ("导出目录：{0}" -f $OutDir) -ForegroundColor Green
