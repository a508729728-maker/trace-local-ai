<#
.SYNOPSIS
测试版打包流程（开启本地插件导入功能 + 开发诊断日志）

.DESCRIPTION
与正式版 build.ps1 的区别：
  1. 使用 `-tags localimport` 构建标记 → LocalImportEnabled=true，前端显示「本地导入」入口
  2. 使用 `-tags devlog` 构建标记 → DevLogEnabled=true，日志为 DebugLevel 全量诊断输出
     （logrus TextFormatter，含 level=/trace_id 等字段，路径保留原文便于定位）
  3. 产物输出到 release-test/ 目录，不覆盖正式版 release/
  4. 正式版（build.ps1 / build-release.bat）默认不带这些标记：
     功能关闭 + 日志仅 InfoLevel 中文友好格式（路径自动脱敏为 [安装目录]/[用户目录]）
  5. 版本号追加 SemVer 预发布标识 -test.N（版本管理规范 11.9）：
     由 -ldflags 注入 kernel.AppVersion，N 按同版本已有测试包自动递增；VERSION 不写入标识
#>

$ErrorActionPreference = "Stop"

Write-Host "=== 开始测试版打包（本地导入 + 诊断日志已开启） ===" -ForegroundColor Cyan

# 1. 从统一版本源文件读取版本号
#    注：VERSION 文件带 UTF-8 BOM，Get-Content -Raw 会保留 BOM 字符（U+FEFF），
#    直接拼接会产出形如 "hechugui-xunji-﻿v0.6.0-...zip" 的畸形文件名，故显式剥离。
$version = ((Get-Content "$PSScriptRoot\..\VERSION" -Raw) -replace '^\uFEFF', '').Trim()

# 测试版版本标识（版本管理规范 11.9）：正式版本号追加 SemVer 预发布标识 -test.N，
# N 按同版本已有测试包自动递增。标识仅注入二进制与产物名，不写回 VERSION，
# 保证版本源始终是正式版本号（v0.10.0-test.1 < v0.10.0）。
$testDir = "release-test"
if (-not (Test-Path $testDir)) { New-Item -ItemType Directory -Path $testDir -Force | Out-Null }
$testSeq = 1
foreach ($scanDir in @($testDir, (Join-Path $testDir "archive"))) {
    if (-not (Test-Path $scanDir)) { continue }
    $existingZips = Get-ChildItem -LiteralPath $scanDir -Filter "hechugui-xunji-$version-test.*-portable.zip" -File -ErrorAction SilentlyContinue
    foreach ($z in $existingZips) {
        if ($z.Name -match '-test\.(\d+)-portable\.zip$' -and [int]$Matches[1] -ge $testSeq) {
            $testSeq = [int]$Matches[1] + 1
        }
    }
}
$testVersion = "$version-test.$testSeq"
Write-Host "`n--- 当前版本: $version（测试版标识: $testVersion）---" -ForegroundColor Yellow

# 2. 清理环境
Write-Host "`n--- 步骤 1: 清理环境 ---"
& .\scripts\clean.ps1

# 3. Wails 构建（含前端依赖安装 + 绑定生成 + 前端编译 + localimport 标记）
#    注意：wails 的 LockFile 等提示写在 stderr，在 PS 5.1 的 $ErrorActionPreference=Stop 下
#    会被误判为 NativeCommandError 终止脚本（即使 2>&1 捕获也无效）。故调用期间临时降级
#    为 Continue，仅以退出码判断成败。
Write-Host "`n--- 步骤 2: Wails 构建（-tags localimport,devlog） ---" -ForegroundColor Yellow
$oldEAP = $ErrorActionPreference
$ErrorActionPreference = "Continue"
$wailsOut = & wails build -clean -tags "localimport,devlog" -ldflags "-s -w -H windowsgui -X hechugui-xunji/internal/kernel.AppVersion=$testVersion" 2>&1
$ErrorActionPreference = $oldEAP
$wailsOut | ForEach-Object { Write-Host $_ }
if ($LASTEXITCODE -ne 0) { throw "Wails 测试版构建失败" }
Write-Host "✓ Wails 测试版构建完成"

# 2.1 还原开发态运行数据：clean.ps1 在删除 build/bin 前把 plugins/data 暂存到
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

# 4. 整理产物到 release-test/（测试版独立目录，不覆盖正式版；目录已在步骤 0 创建）
Write-Host "`n--- 步骤 3: 整理产物 ---" -ForegroundColor Yellow
Copy-Item "build/bin/hechugui-xunji.exe" -Destination "$testDir/hechugui-xunji.exe" -Force

# 4.5 复制 onnxruntime.dll（ONNX 运行时必需依赖）
if (Test-Path "onnxruntime.dll") {
    Copy-Item "onnxruntime.dll" -Destination "$testDir/onnxruntime.dll" -Force
    Write-Host "  + onnxruntime.dll"
} else {
    Write-Host "  ! WARNING: onnxruntime.dll not found in project root!" -ForegroundColor Red
}

# 4.6 复制 marketplace 公钥目录（保持与正式版 portable 结构一致）
#    注：目标目录已存在时 Copy-Item -Recurse 会把源目录嵌套进去（marketplace\marketplace\...），
#    故先清空目标再拷贝，保证脚本可重复执行且产物结构稳定。
if (Test-Path "release/marketplace") {
    if (Test-Path "$testDir/marketplace") { Remove-Item "$testDir/marketplace" -Recurse -Force }
    Copy-Item "release/marketplace" -Destination "$testDir/marketplace" -Recurse -Force
}

# 5. 生成测试版压缩包
Write-Host "`n--- 步骤 4: 生成测试版压缩包 ---" -ForegroundColor Yellow
$zipPath = "$testDir/hechugui-xunji-$testVersion-portable.zip"
if (Test-Path $zipPath) { Remove-Item $zipPath -Force }
# 组装 zip 内容清单：仅包含实际存在的产物，marketplace 缺失时跳过（避免 Compress-Archive 报错中断打包）
$zipItems = @("$testDir/hechugui-xunji.exe", "$testDir/onnxruntime.dll")
if (Test-Path "$testDir/marketplace") { $zipItems += "$testDir/marketplace" }
# 刚构建完的 28.7MB exe 会被杀软实时扫描短暂锁住，写条目可能抛 IO 异常，
# 故写入后自检 exe 是否入包，缺了就等锁释放重试。
# 压缩不用 Compress-Archive：Windows PowerShell 5.1 底层走 .NET Framework 的
# ZipFile，嵌套路径会写成反斜杠（marketplace\key.pem 之类），不符合 zip 规范，
# 也会被主程序自动更新的路径校验判为「异常路径」（v0.7.2 事故根因，
# 正式版 build.ps1 已同根因改造），故改为逐条写入并强制正斜杠条目名，
# 一并排除本机运行时产物（marketplace/device_id、downloads/）。
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
$testRoot = (Resolve-Path $testDir).Path
$zipFull = [System.IO.Path]::GetFullPath((Join-Path $testRoot "hechugui-xunji-$testVersion-portable.zip"))
$hasExe = $false
$entryNames = @()
foreach ($i in 1..3) {
    if (Test-Path $zipPath) { Remove-Item $zipPath -Force }
    $entryNames = @()
    $zip = [System.IO.Compression.ZipFile]::Open($zipFull, [System.IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($item in $zipItems) {
            if (-not (Test-Path $item)) { continue }
            if (Test-Path $item -PathType Container) {
                Get-ChildItem $item -Recurse -File | Where-Object {
                    $_.Name -ne "device_id" -and $_.DirectoryName -notlike "*\downloads*"
                } | ForEach-Object {
                    $rel = $_.FullName.Substring($testRoot.Length + 1) -replace '\\', '/'
                    [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                        $zip, $_.FullName, $rel, [System.IO.Compression.CompressionLevel]::Optimal) | Out-Null
                    $entryNames += $rel
                }
            } else {
                $rel = Split-Path $item -Leaf
                [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                    $zip, $item, $rel, [System.IO.Compression.CompressionLevel]::Optimal) | Out-Null
                $entryNames += $rel
            }
        }
    } catch {
        # 杀软实时扫描锁文件属常见瞬态，降级为非终止错误交给自检重试
        Write-Host "  ! 写入条目失败: $($_.Exception.Message)" -ForegroundColor Yellow
    } finally {
        $zip.Dispose()
    }
    $badEntry = $entryNames | Where-Object { $_ -like '*\*' }
    if ($badEntry) {
        throw "压缩包条目命名异常（含反斜杠，更新安装会被判为异常路径）: $($badEntry -join ', ')"
    }
    $zip = [System.IO.Compression.ZipFile]::OpenRead((Resolve-Path $zipPath))
    $hasExe = [bool]($zip.Entries | Where-Object { $_.FullName -eq "hechugui-xunji.exe" })
    $zip.Dispose()
    if ($hasExe) { break }
    Write-Host "  ! 压缩包缺少主程序（文件被占用，常见于杀软实时扫描），重试 $i/3..." -ForegroundColor Yellow
    Start-Sleep -Seconds 5
}
if (-not $hasExe) { throw "压缩包自检失败：重试 3 次后 hechugui-xunji.exe 仍未入包，请检查杀软占用后重跑" }
$zipSize = [math]::Round((Get-Item $zipPath).Length / 1MB, 1)
Write-Host "  + 条目: $($entryNames -join ', ')"
Write-Host "✓ 测试版压缩包生成完成: $zipPath ($zipSize MB)"

Write-Host "`n=== 测试版打包完成 ===" -ForegroundColor Green
Write-Host "产物路径: $zipPath"
