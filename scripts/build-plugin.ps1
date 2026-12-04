<#
.SYNOPSIS
插件标准化打包流程（通用脚本，已接入 vector / notes）

.DESCRIPTION
单一权威打包链：版本一致性校验 -> 编译插件 -> 组装 staging -> plugin.json 必填字段断言
-> lite/full 双包 -> zip 条目后验 -> 旧版归档 -> 部署 release-test。
杜绝手工打包缺胳膊少腿：任何一步校验不过即中止，不产出半成品包。

用法：
  .\scripts\build-plugin.ps1                          # vector，版本自动读 version.go
  .\scripts\build-plugin.ps1 -PluginId notes          # notes，版本自动读 version.go
  .\scripts\build-plugin.ps1 -Version 0.3.48          # 显式指定（须与 version.go 一致）
  .\scripts\build-plugin.ps1 -NoBuild -NoDeploy       # 只重打包不编译、不部署
#>
param(
    [string]$PluginId = "vector",
    [string]$Version = "",
    [switch]$NoBuild,
    [switch]$NoDeploy,
    [switch]$NoArchive
)

$ErrorActionPreference = "Stop"

# ===== 路径常量（全部绝对路径：本机相对路径会随工作目录漂移）=====
$repoRoot    = (Resolve-Path "$PSScriptRoot\..").Path
$stagingRoot = Join-Path $repoRoot "staging"
$outDir      = Join-Path (Split-Path -Parent $repoRoot) "chajian"   # 仓库同级 chajian\
$archiveDir  = Join-Path $outDir "_archive"
$deployDir   = Join-Path $repoRoot "release-test\plugins\$PluginId"

Write-Host "=== 插件标准化打包: $PluginId ===" -ForegroundColor Cyan

# ===== 步骤 1: 版本一致性（唯一版本源 = internal/plugin/version.go）=====
$capId  = (Get-Culture).TextInfo.ToTitleCase($PluginId)
$verVar = "Version$($capId)Plugin"
$verGo  = Join-Path $repoRoot "internal\plugin\version.go"
$verSrc = Join-Path $repoRoot "internal\plugin\$PluginId\version.go"
if    (Test-Path $verGo)  { $versionFile = $verGo }
elseif (Test-Path $verSrc) { $versionFile = $verSrc }
else  { throw "找不到版本常量文件（$verGo / $verSrc）" }

$match = Select-String -Path $versionFile -Pattern ([regex]::Escape($verVar) + '\s*=\s*"([^"]+)"') |
         Select-Object -First 1
if (-not $match) { throw "$($versionFile) 中未找到版本常量 $verVar" }
$versionGo = $match.Matches[0].Groups[1].Value

if ($Version -eq "") { $Version = $versionGo }
elseif ($Version -ne $versionGo) {
    throw "版本不一致：参数 -Version $Version != version.go $verVar=$versionGo（先同步版本落点再打包）"
}
Write-Host "`n--- 版本: v$Version（来源 $verVar）---" -ForegroundColor Yellow

# ===== 步骤 2: staging 组装（不存在则从最近一版克隆，exe 除外）=====
$stagingDir = Join-Path $stagingRoot "$PluginId-v$Version"
if (-not (Test-Path $stagingDir)) {
    $prev = Get-ChildItem $stagingRoot -Directory -Filter "$PluginId-v*" |
            Where-Object { $_.Name -ne "$PluginId-v$Version" } |
            Sort-Object { [version]($_.Name -replace "^$PluginId-v", '') } |
            Select-Object -Last 1
    if (-not $prev) { throw "staging 中找不到 $PluginId 任何历史版本目录，无法克隆基线" }
    Copy-Item $prev.FullName -Destination $stagingDir -Recurse
    Get-ChildItem $stagingDir -Filter "*.exe" | Remove-Item -Force
    Write-Host "  + 已从 $($prev.Name) 克隆 staging 基线（不含 exe）"
}
$binaryName = "$PluginId-plugin.exe"
$binaryPath = Join-Path $stagingDir $binaryName

# ===== 步骤 3: 编译（标准参数，与主程序正式版同族）=====
# 编译目标：插件源码统一位于 ./plugins_private/cmd/<id>
$goTarget = "./plugins_private/cmd/$PluginId"
if (-not $NoBuild) {
    Write-Host "`n--- 步骤 3: 编译插件 ---" -ForegroundColor Yellow
    Push-Location $repoRoot
    try {
        go build -tags "desktop,production" -trimpath `
            -ldflags "-s -w -H windowsgui" `
            -o "$binaryPath" "$goTarget"
        if ($LASTEXITCODE -ne 0) { throw "go build 失败（exit $LASTEXITCODE）" }
    } finally { Pop-Location }
    $exeSize = (Get-Item $binaryPath).Length
    if ($exeSize -lt 1MB) { throw "编译产物异常偏小（$exeSize B），疑似空壳" }
    Write-Host "  + $binaryName ($([math]::Round($exeSize/1MB,1)) MB)"
} else {
    if (-not (Test-Path $binaryPath)) { throw "-NoBuild 但 staging 内无 $binaryName" }
    Write-Host "`n--- 步骤 3: 跳过编译（-NoBuild，沿用现有 exe）---" -ForegroundColor Yellow
}

# ===== 步骤 4: plugin.json 规范化 + 必填字段断言（商城包契约核心门）=====
Write-Host "`n--- 步骤 4: plugin.json 必填字段校验 ---" -ForegroundColor Yellow
$pluginJsonPath = Join-Path $stagingDir "plugin.json"
if (-not (Test-Path $pluginJsonPath)) { throw "staging 缺少 plugin.json" }

# 定向字符串替换而非 JSON 重序列化：保留原始格式/中文，避免 PS5.1 把非 ASCII 转 \uXXXX
$raw = [IO.File]::ReadAllText($pluginJsonPath)
$raw = $raw -replace '"version"\s*:\s*"[^"]*"', ('"version": "' + $Version + '"')
$raw = $raw -replace '"binary"\s*:\s*"[^"]*"',  ('"binary": "' + $binaryName + '"')
[IO.File]::WriteAllText($pluginJsonPath, $raw, (New-Object System.Text.UTF8Encoding($false)))

$manifest = [IO.File]::ReadAllText($pluginJsonPath) | ConvertFrom-Json
$requiredChecks = @(
    @{ Name = "id 非空";            OK = ($manifest.id -ne "") },
    @{ Name = "id 白名单";          OK = ($manifest.id -match '^[a-zA-Z0-9_-]+$') },
    @{ Name = "id 与参数一致";      OK = ($manifest.id -eq $PluginId) },
    @{ Name = "name 非空";          OK = ($manifest.name -ne "") },
    @{ Name = "version 非空且一致"; OK = ($manifest.version -eq $Version) },
    @{ Name = "binary 非空（商城包契约必填）"; OK = ($manifest.binary -ne "") },
    @{ Name = "binary 指向文件存在"; OK = (Test-Path (Join-Path $stagingDir $manifest.binary)) },
    @{ Name = "ui_component 非空（窗口型插件豁免）"; OK = (($manifest.ui_component -ne "") -or ($manifest.ui_mode -eq "window")) },
    @{ Name = "variant 声明（full/lite，商城契约）"; OK = ($manifest.variant -in @("full", "lite")) },
    @{ Name = "min_sdk_version 格式（若声明）"; OK = (($null -eq $manifest.min_sdk_version) -or ($manifest.min_sdk_version -eq "") -or ($manifest.min_sdk_version -match '^\d+(\.\d+)*$')) }
)
$failed = $requiredChecks | Where-Object { -not $_.OK }
if ($failed) {
    $failed | ForEach-Object { Write-Host "  ✗ $($_.Name)" -ForegroundColor Red }
    throw "plugin.json 必填字段校验失败（商城安装会被服务端拒绝）：$(($failed | ForEach-Object Name) -join ' / ')"
}
$requiredChecks | ForEach-Object { Write-Host "  ✓ $($_.Name)" }

# ===== 步骤 5: 打包 full（登记了 lite 依赖的插件加产 lite）=====
Write-Host "`n--- 步骤 5: 生成 zip ---" -ForegroundColor Yellow
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem

# lite 清单：exe + plugin.json + 各插件运行时最小依赖（新插件在此登记）
# 仅当登记了 lite 依赖才产 lite 包——单 exe 插件 lite 与 full 等价，产出只是冗余
$liteExtras = @{ vector = @("onnxruntime.dll") }
$liteFiles  = @($binaryName, "plugin.json")
if ($liteExtras.ContainsKey($PluginId)) { $liteFiles += $liteExtras[$PluginId] }
$makeLite = ($liteExtras.ContainsKey($PluginId) -and $liteExtras[$PluginId].Count -gt 0)

# zip 内 plugin.json 按包类型渲染 variant：full/lite 两包声明不同，不能共用 staging 原文
function Get-RenderedManifestJson {
    param([string]$Variant)
    $raw = [IO.File]::ReadAllText($pluginJsonPath)
    if ($raw -match '"variant"\s*:') {
        $raw = $raw -replace '"variant"\s*:\s*"[^"]*"', ('"variant": "' + $Variant + '"')
    } else {
        $raw = $raw -replace '"binary"\s*:\s*"[^"]*"',
            ('"binary": "' + $binaryName + '",' + "`r`n  " + '"variant": "' + $Variant + '"')
    }
    return $raw
}

function New-PluginZip {
    param([string]$ZipPath, [string[]]$Files, [string]$Variant)
    if (Test-Path $ZipPath) { Remove-Item $ZipPath -Force }
    $zip = [System.IO.Compression.ZipFile]::Open($ZipPath, [System.IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($f in $Files) {
            if ($f -eq "plugin.json") {
                # 入包内容为渲染后的 manifest（variant 按包类型），UTF8 无 BOM
                $entry = $zip.CreateEntry("plugin.json")
                $rendered = Get-RenderedManifestJson -Variant $Variant
                $sw = New-Object System.IO.StreamWriter(
                    $entry.Open(), (New-Object System.Text.UTF8Encoding($false)))
                $sw.Write($rendered)
                $sw.Close()
                continue
            }
            $src = Join-Path $stagingDir $f
            if (-not (Test-Path $src)) { throw "打包清单缺文件: $f" }
            [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                $zip, $src, ($f -replace '\\', '/'),
                [System.IO.Compression.CompressionLevel]::Optimal) | Out-Null
        }
    } finally { $zip.Dispose() }
}

function Assert-PluginZip {
    param([string]$ZipPath, [int]$MinEntries, [string]$Label, [string]$Variant)
    $z = [System.IO.Compression.ZipFile]::OpenRead($ZipPath)
    try {
        if ($z.Entries.Count -lt $MinEntries) { throw "$Label 条目数异常: $($z.Entries.Count) < $MinEntries" }
        $bad = $z.Entries | Where-Object { $_.FullName -like '*\*' }
        if ($bad) { throw "$Label 条目含反斜杠（不符合 zip 规范，v0.7.2 事故根因）: $($bad.FullName -join ', ')" }
        foreach ($must in @($binaryName, "plugin.json")) {
            if (-not ($z.Entries | Where-Object { $_.FullName -eq $must })) {
                throw "$Label 缺少必含文件: $must"
            }
        }
        foreach ($extra in $liteFiles) {
            if ($Variant -eq "lite" -and -not ($z.Entries | Where-Object { $_.FullName -eq $extra })) {
                throw "$Label 缺少 lite 依赖: $extra"
            }
        }
        # 读回包内 plugin.json 复核契约字段
        $e = $z.Entries | Where-Object { $_.FullName -eq "plugin.json" } | Select-Object -First 1
        $sr = New-Object IO.StreamReader($e.Open())
        $inner = $sr.ReadToEnd(); $sr.Close()
        $mj = $inner | ConvertFrom-Json
        if ($mj.binary -ne $binaryName)     { throw "$Label 包内 binary=[$($mj.binary)] 非法，应为 $binaryName" }
        if ($mj.version -ne $Version)       { throw "$Label 包内 version=$($mj.version) != $Version" }
        if ($mj.id -ne $PluginId)           { throw "$Label 包内 id=$($mj.id) != $PluginId" }
        if ($mj.variant -ne $Variant)       { throw "$Label 包内 variant=[$($mj.variant)] != $Variant（变体缺失/错标会被商城拒绝）" }
        Write-Host "  ✓ $Label : $($z.Entries.Count) 条目, $([math]::Round((Get-Item $ZipPath).Length/1MB,1)) MB"
    } finally { $z.Dispose() }
}

$fullZip = Join-Path $outDir "$PluginId-v$Version.zip"
$liteZip = Join-Path $outDir "$PluginId-v$Version-lite.zip"
$allFiles = @(Get-ChildItem $stagingDir -Recurse -File | ForEach-Object {
    $_.FullName.Substring($stagingDir.Length + 1)
})
New-PluginZip -ZipPath $fullZip -Files $allFiles -Variant "full"
Assert-PluginZip -ZipPath $fullZip -MinEntries $allFiles.Count -Label "full" -Variant "full"
if ($makeLite) {
    New-PluginZip -ZipPath $liteZip -Files $liteFiles -Variant "lite"
    Assert-PluginZip -ZipPath $liteZip -MinEntries $liteFiles.Count -Label "lite" -Variant "lite"
} else {
    Write-Host "  - lite：未登记 lite 依赖（lite 与 full 等价），跳过" -ForegroundColor DarkGray
}

# ===== 步骤 6: 旧版归档 =====
if (-not $NoArchive) {
    Write-Host "`n--- 步骤 6: 归档旧版 ---" -ForegroundColor Yellow
    if (-not (Test-Path $archiveDir)) { New-Item $archiveDir -ItemType Directory -Force | Out-Null }
    Get-ChildItem $outDir -Filter "$PluginId-v*.zip" |
        Where-Object { $_.Name -notmatch "-v$([regex]::Escape($Version))(-lite)?\.zip$" } |
        ForEach-Object {
            Move-Item $_.FullName -Destination $archiveDir -Force
            Write-Host "  → 归档 $($_.Name)"
        }
}

# ===== 步骤 7: 部署 release-test（exe + plugin.json + 顶层 dll）=====
if (-not $NoDeploy) {
    Write-Host "`n--- 步骤 7: 部署 release-test ---" -ForegroundColor Yellow
    if (-not (Test-Path $deployDir)) { New-Item $deployDir -ItemType Directory -Force | Out-Null }
    Copy-Item $binaryPath     -Destination $deployDir -Force
    Copy-Item $pluginJsonPath -Destination $deployDir -Force
    Get-ChildItem $stagingDir -Filter "*.dll" | ForEach-Object {
        Copy-Item $_.FullName -Destination $deployDir -Force
        Write-Host "  + $($_.Name)"
    }
    Write-Host "  + $binaryName, plugin.json → $deployDir"
}

Write-Host "`n=== 插件打包完成: $PluginId v$Version ===" -ForegroundColor Green
Write-Host "  full: $fullZip"
if ($makeLite) { Write-Host "  lite: $liteZip" }
