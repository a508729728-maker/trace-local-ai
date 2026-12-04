﻿<#
.SYNOPSIS
便携实例数据快照：把实例的 data + plugins 复制为带时间戳的快照，自动保留最近 N 份

.DESCRIPTION
背景：2026-11-13 release-test 知识库被手动清空且无任何备份——插件卸载留存机制是
"搬走→搬回"（不留副本），只保护插件自身的卸载/升级动作，手动删目录完全绕过它。
本脚本在清空/重装/大版本升级实例前先做一次目录级快照（robocopy，不压缩，
快照即最终形态，可直接整目录拷回）。

设计要点：
- 快照默认存放在实例目录的【同级】backups/ 下，绝不放实例内部：
  手动清空实例目录时连备份一起没，就失去保护意义
- 默认排除日志与下载缓存（体积大、无恢复价值）；-IncludeLogs 可包含
- -ExcludeModels 排除 plugins/*/model（大模型可从商城重新下载，默认包含）
- 保留最近 -Keep 份（默认 5），更早的同实例快照自动清理

用法：
  powershell -ExecutionPolicy Bypass -File scripts\backup-instance.ps1 -InstanceDir <实例目录>
  powershell -File scripts\backup-instance.ps1 -InstanceDir .\release-test -Keep 3 -ExcludeModels

恢复方法：退出应用后，把快照内的 data/、plugins/ 整目录覆盖回实例目录即可。
#>

param(
    [Parameter(Mandatory = $true, Position = 0)][string]$InstanceDir,
    [int]$Keep = 5,
    [string]$DestRoot = "",
    [switch]$ExcludeModels,
    [switch]$IncludeLogs
)

$ErrorActionPreference = "Stop"

# 1. 解析并校验实例目录（data/ 或 plugins/ 至少存在其一，否则不像便携实例）
$resolved = Resolve-Path -LiteralPath $InstanceDir -ErrorAction Stop
$instanceDir = $resolved.Path
if (-not (Test-Path -LiteralPath (Join-Path $instanceDir "data")) -and
    -not (Test-Path -LiteralPath (Join-Path $instanceDir "plugins"))) {
    Write-Host "目录下没有 data/ 或 plugins/，不像便携实例目录：$instanceDir" -ForegroundColor Red
    exit 1
}

$instanceName = Split-Path -Leaf $instanceDir
$instanceParent = Split-Path -Parent $instanceDir

# 2. 快照目的地：默认实例同级 backups/（实例外部，见头部说明）
if ([string]::IsNullOrWhiteSpace($DestRoot)) {
    $DestRoot = Join-Path $instanceParent "backups"
}
New-Item -ItemType Directory -Path $DestRoot -Force | Out-Null

if ($Keep -lt 1) { $Keep = 1 }

$stamp = Get-Date -Format "yyyyMMdd_HHmmss"
$snapshotDir = Join-Path $DestRoot "$($instanceName)_$stamp"

Write-Host "=== 实例数据快照 ===" -ForegroundColor Cyan
Write-Host "实例目录 : $instanceDir"
Write-Host "快照位置 : $snapshotDir"
Write-Host "建议先退出应用再快照，避免数据库/索引文件处于写入中间态。" -ForegroundColor Yellow

# 3. robocopy 复制 data + plugins（/MT 多线程；robocopy 退出码 0-7 均为成功，>=8 为失败）
# /XD 按目录名过滤（作用于所有层级）：logs=插件与应用日志，downloads=商城下载缓存
$xdNames = @("downloads", "cache", "tmp")
if (-not $IncludeLogs) { $xdNames += "logs" }
if ($ExcludeModels) { $xdNames += "model" }
$xdArgs = @("/XD") + $xdNames

$totalStart = Get-Date
$failed = $false
foreach ($item in @("data", "plugins")) {
    $src = Join-Path $instanceDir $item
    if (-not (Test-Path -LiteralPath $src)) { continue }
    $dst = Join-Path $snapshotDir $item
    Write-Host "`n--- 复制 $item ...（大目录可能耗时数分钟）---" -ForegroundColor Yellow
    robocopy $src $dst /E /COPY:DAT /DCOPY:DAT /R:1 /W:1 /MT:8 /NFL /NDL /NP @xdArgs | Out-Null
    $code = $LASTEXITCODE
    if ($code -ge 8) {
        Write-Host "robocopy 复制 $item 失败（退出码 $code），快照可能不完整！" -ForegroundColor Red
        $failed = $true
    } else {
        Write-Host "OK $item 复制完成（robocopy 退出码 $code）"
    }
}
$elapsed = ((Get-Date) - $totalStart).ToString("hh\:mm\:ss")

if ($failed) {
    Write-Host "`n=== 快照未完成（存在复制失败项），请检查后再操作实例数据 ===" -ForegroundColor Red
    exit 2
}

# 4. 快照体积速览
$size = 0
Get-ChildItem -LiteralPath $snapshotDir -Recurse -File -Force -ErrorAction SilentlyContinue | ForEach-Object { $size += $_.Length }
Write-Host ("`n快照完成：{0:N1} MB，用时 {1}" -f ($size / 1MB), $elapsed) -ForegroundColor Green

# 5. 保留最近 Keep 份，清理更早的同实例快照
$pattern = "$($instanceName)_*"
$expired = @(Get-ChildItem -LiteralPath $DestRoot -Directory -Filter $pattern -ErrorAction SilentlyContinue |
    Sort-Object Name -Descending |
    Select-Object -Skip $Keep)
foreach ($dir in $expired) {
    Write-Host "清理过期快照: $($dir.Name)" -ForegroundColor DarkGray
    Remove-Item -LiteralPath $dir.FullName -Recurse -Force -ErrorAction SilentlyContinue
}

Write-Host "`n恢复方法：退出应用后，把快照内的 data/、plugins/ 整目录覆盖回实例目录。" -ForegroundColor Cyan
Write-Host "=== 完成 ===" -ForegroundColor Green
