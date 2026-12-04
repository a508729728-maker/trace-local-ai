<#
.SYNOPSIS
完整的 Windows 打包流程

.DESCRIPTION
清理环境 -> 前端构建 -> Wails 构建 -> 校验 -> 生成压缩包
#>

$ErrorActionPreference = "Stop"

Write-Host "=== 开始打包 ===" -ForegroundColor Cyan

# 1. 从统一版本源文件读取版本号
#    注：VERSION 文件带 UTF-8 BOM，Get-Content -Raw 会保留 BOM 字符（U+FEFF），
#    直接拼接会产出形如 "hechugui-xunji-﻿v0.6.0-...zip" 的畸形文件名，故显式剥离。
$version = ((Get-Content "$PSScriptRoot\..\VERSION" -Raw) -replace '^\uFEFF', '').Trim()
Write-Host "`n--- 当前版本: $version ---" -ForegroundColor Yellow

# 2. 清理环境
Write-Host "`n--- 步骤 1: 清理环境 ---"
& .\scripts\clean.ps1

# 3. Wails 构建（含前端依赖安装 + 绑定生成 + 前端编译）
Write-Host "`n--- 步骤 2: Wails 构建 ---" -ForegroundColor Yellow
wails build -clean
Write-Host "✓ Wails 构建完成"

# 3.1 还原开发态运行数据：clean.ps1 在删除 build/bin 前把 plugins/data 暂存到
#     .dev-runtime-backup（wails build -clean 会整目录重建 build/bin），此处原样还原，
#     保证本地已安装插件、用户配置与索引不会因打包而丢失。
$devRuntimeBackup = Join-Path (Get-Location).Path ".dev-runtime-backup"
if (Test-Path -LiteralPath $devRuntimeBackup) {
    foreach ($runtimeItem in Get-ChildItem -LiteralPath $devRuntimeBackup -Directory) {
        $runtimeDst = Join-Path "build\bin" $runtimeItem.Name
        if (Test-Path -LiteralPath $runtimeDst) { Remove-Item -LiteralPath $runtimeDst -Recurse -Force }
        Move-Item -LiteralPath $runtimeItem.FullName -Destination $runtimeDst -Force
        Write-Host "  < 还原开发态运行数据: build/bin/$($runtimeItem.Name)"
    }
    Remove-Item -LiteralPath $devRuntimeBackup -Recurse -Force -ErrorAction SilentlyContinue
}

# 4. 复制产物（含关键原生依赖）
Write-Host "`n--- 步骤 3: 整理产物 ---" -ForegroundColor Yellow
Copy-Item "build/bin/hechugui-xunji.exe" -Destination "release/" -Force

# 5.5 复制 onnxruntime.dll（ONNX 运行时必需依赖）
if (Test-Path "onnxruntime.dll") {
    Copy-Item "onnxruntime.dll" -Destination "release/" -Force
    $dllSize = [math]::Round((Get-Item "release/onnxruntime.dll").Length / 1MB, 1)
    Write-Host "  + onnxruntime.dll ($dllSize MB)"
} else {
    Write-Host "  ! WARNING: onnxruntime.dll not found in project root!" -ForegroundColor Red
    Write-Host "    向量插件功能将不可用，用户需手动下载 onnxruntime.dll" -ForegroundColor Yellow
}

Write-Host "✓ 产物整理完成"

Write-Host "`n--- 步骤 4: 校验产物 ---" -ForegroundColor Yellow
& .\scripts\validate.ps1

Write-Host "`n--- 步骤 5: 生成压缩包 ---" -ForegroundColor Yellow
$zipPath = "release/hechugui-xunji-$version-portable.zip"
if (Test-Path $zipPath) {
    Remove-Item $zipPath -Force
}

# 逐条写入 zip 条目（不用 Compress-Archive）：Windows PowerShell 5.1 的
# Compress-Archive 底层走 .NET Framework 的 ZipFile，嵌套路径会写成反斜杠
# （marketplace\key.pem 之类），既不符合 zip 规范，也会被主程序自动更新的
# 路径校验判为「异常路径」而中止安装（v0.7.2 线上事故根因）。
# 生成时一并排除：本机运行时产物（marketplace/device_id、downloads/）与残留历史 zip。
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
$releaseRoot = (Resolve-Path "release").Path
$zipFull = [System.IO.Path]::GetFullPath((Join-Path $releaseRoot "hechugui-xunji-$version-portable.zip"))
$zip = [System.IO.Compression.ZipFile]::Open($zipFull, [System.IO.Compression.ZipArchiveMode]::Create)
$entryNames = @()
try {
    Get-ChildItem "release" -Recurse -File | Where-Object {
        $_.FullName -ne $zipFull -and
        $_.Extension -ne ".zip" -and
        $_.Name -ne "device_id" -and
        $_.DirectoryName -notlike "*\downloads*"
    } | ForEach-Object {
        $rel = $_.FullName.Substring($releaseRoot.Length + 1) -replace '\\', '/'
        [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
            $zip, $_.FullName, $rel, [System.IO.Compression.CompressionLevel]::Optimal) | Out-Null
        $entryNames += $rel
    }
} finally {
    $zip.Dispose()
}
$badEntry = $entryNames | Where-Object { $_ -like '*\*' }
if ($badEntry) {
    throw "压缩包条目命名异常（含反斜杠，更新安装会被判为异常路径）: $($badEntry -join ', ')"
}
$zipSize = [math]::Round((Get-Item $zipPath).Length / 1MB, 1)
Write-Host "  + 条目: $($entryNames -join ', ')"
Write-Host "✓ 压缩包生成完成: $zipPath ($zipSize MB)"

Write-Host "`n=== 打包完成 ===" -ForegroundColor Green
Write-Host "产物路径: $zipPath"