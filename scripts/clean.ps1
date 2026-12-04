<#
.SYNOPSIS
清理项目目录，确保干净的打包环境

.DESCRIPTION
删除构建产物、缓存与临时文件，为打包做准备。
默认不触碰用户运行数据：根目录 cache/data/index/logs 与数据库/配置等用户数据
仅在显式传入 -DeepClean 时才清理——便携版按 exe 所在目录存放运行数据，
根目录 data/plugins/logs 属于开发态真实数据，误删等同用户清库
（2026-11-13 release-test 知识库丢失事故的防范措施之一）。
注意：只扫描已知数据目录（cache/data/index/logs/plugins/build/release/frontend），
避免全树递归扫描 .git/node_modules 等无关目录导致清理阶段异常缓慢（甚至卡死）。
#>
param([switch]$DeepClean)

$ErrorActionPreference = "SilentlyContinue"

Write-Host "=== 开始清理 ===" -ForegroundColor Cyan
if ($DeepClean) {
    Write-Host "!!! DeepClean 模式：将连同根目录 data/index/logs 等用户运行数据一起删除 !!!" -ForegroundColor Red
}

# 任何模式都执行的打包产物卫生扫描（build/release/frontend 内的 db/config/log 残留）
$artifactDirs = @("build", "release", "frontend")
# 仅 -DeepClean 才扫描的用户数据目录
$userDataDirs = @("cache", "data", "index", "logs", "plugins")
$root = (Get-Location).Path

function Remove-MatchingFiles {
    param(
        [string[]]$Patterns,
        [string[]]$Dirs
    )
    foreach ($dir in $Dirs) {
        if (-not (Test-Path -LiteralPath $dir)) { continue }
        Get-ChildItem -LiteralPath $dir -Recurse -Force -File -ErrorAction SilentlyContinue |
            Where-Object {
                foreach ($p in $Patterns) { if ($_.Name -like $p) { return $true } }
                return $false
            } |
            Remove-Item -Force -ErrorAction SilentlyContinue
    }
}

# 1. 删除数据库文件（默认只清构建产物目录；-DeepClean 才连同根目录与用户数据目录）
Write-Host "`n--- 删除数据库文件 ---" -ForegroundColor Yellow
$scanDirs = if ($DeepClean) { $userDataDirs + $artifactDirs } else { $artifactDirs }
Remove-MatchingFiles -Patterns @("*.db", "*.db-shm", "*.db-wal") -Dirs $scanDirs
if ($DeepClean) {
    Get-ChildItem -LiteralPath $root -File -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like "*.db" -or $_.Name -like "pebble.db*" } |
        Remove-Item -Force -ErrorAction SilentlyContinue
    foreach ($dir in $userDataDirs) {
        if (Test-Path -LiteralPath $dir) {
            Get-ChildItem -LiteralPath $dir -Recurse -Directory -Filter "pebble.db*" -ErrorAction SilentlyContinue |
                Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
}
Write-Host "✓ 数据库文件已清理"

# 2. 删除配置文件（用户数据，仅 -DeepClean）
Write-Host "`n--- 删除配置文件 ---" -ForegroundColor Yellow
if ($DeepClean) {
    Remove-MatchingFiles -Patterns @("config.*", ".env*", "*.env*") -Dirs @("data", "cache")
    Get-ChildItem -LiteralPath $root -File -Force -ErrorAction SilentlyContinue |
        Where-Object {
            $_.Name -like "config.*" -or $_.Name -like ".env*" -or $_.Name -like "*.env*"
        } |
        Remove-Item -Force -ErrorAction SilentlyContinue
}
Write-Host "✓ 配置文件已清理"

# 3. 删除缓存和临时目录（data/index 属用户运行数据，仅 -DeepClean）
Write-Host "`n--- 删除缓存目录 ---" -ForegroundColor Yellow
if ($DeepClean) {
    foreach ($cacheDir in @("cache", ".cache", "tmp", "temp", ".temp", "data", "index")) {
        if (Test-Path -LiteralPath $cacheDir) {
            Remove-Item -LiteralPath $cacheDir -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
    Write-Host "✓ 缓存与用户数据目录已清理"
} else {
    Write-Host "✓ 默认保留 data/cache 等用户数据目录（-DeepClean 才清理）"
}

# 4. 删除日志和调试文件（根目录与用户数据目录仅 -DeepClean；构建产物目录始终清理）
Write-Host "`n--- 删除日志文件 ---" -ForegroundColor Yellow
if ($DeepClean) {
    if (Test-Path -LiteralPath "logs") { Remove-Item -LiteralPath "logs" -Recurse -Force -ErrorAction SilentlyContinue }
    Remove-MatchingFiles -Patterns @("*.log", "*.trace", "*.dump") -Dirs @("data", "cache", "plugins")
    Get-ChildItem -LiteralPath $root -File -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like "*.log" -or $_.Name -like "*.trace" -or $_.Name -like "*.dump" } |
        Remove-Item -Force -ErrorAction SilentlyContinue
}
Remove-MatchingFiles -Patterns @("*.log", "*.trace", "*.dump") -Dirs $artifactDirs
Write-Host "✓ 日志文件已清理"

# 5. 删除构建产物（仅删除生成产物目录，保留 build/windows 源资源——
#    main.go 的 //go:embed build/windows/icon.ico 依赖它们，删了会导致测试版打包编译失败）
Write-Host "`n--- 删除构建产物 ---" -ForegroundColor Yellow
# 开发态运行数据保护：便携版按 exe 所在目录存放运行时数据，开发构建的 exe 位于
# build/bin，因此 build/bin/plugins（本地已安装插件）与 build/bin/data（用户配置/
# 索引/插件数据）属于运行数据而非构建产物。wails build -clean 会整目录删除 build/bin，
# 故先移出到 .dev-runtime-backup，由打包脚本在构建结束后原样还原，
# 避免每次打包都把本地插件库和用户数据清空（踩坑记录见 .trae/documents）。
$devRuntimeBackup = Join-Path (Get-Location).Path ".dev-runtime-backup"
# 5.0 上次打包中断残留的暂存先还原到 build/bin，再进入下方本次暂存流程。
# 旧实现在此无条件删除整个备份目录——打包中断（构建失败/机器重启）后，残留的
# 开发态插件库与用户数据会被下一次打包永久清掉（2026-11-13 防护改造）。
if (Test-Path -LiteralPath $devRuntimeBackup) {
    foreach ($runtimeItem in @("plugins", "data")) {
        $bakItem = Join-Path $devRuntimeBackup $runtimeItem
        if (-not (Test-Path -LiteralPath $bakItem)) { continue }
        $restoreTarget = Join-Path "build\bin" $runtimeItem
        if (Test-Path -LiteralPath $restoreTarget) {
            Write-Host "  ! 暂存残留无法还原：build/bin/$runtimeItem 已存在，原暂存保留在 .dev-runtime-backup/$runtimeItem，请手动处理" -ForegroundColor Red
            continue
        }
        New-Item -ItemType Directory -Path "build\bin" -Force | Out-Null
        Move-Item -LiteralPath $bakItem -Destination $restoreTarget -Force
        Write-Host "  > 已还原上次打包暂存: .dev-runtime-backup/$runtimeItem -> build/bin/$runtimeItem"
    }
    $leftover = @(Get-ChildItem -LiteralPath $devRuntimeBackup -Force -ErrorAction SilentlyContinue)
    if ($leftover.Count -gt 0) {
        Write-Host "  ! .dev-runtime-backup 仍有未还原内容，本次不删除，请手动处理" -ForegroundColor Red
    } else {
        Remove-Item -LiteralPath $devRuntimeBackup -Recurse -Force -ErrorAction SilentlyContinue
    }
}
foreach ($runtimeItem in @("plugins", "data")) {
    $runtimeSrc = Join-Path "build\bin" $runtimeItem
    if (Test-Path -LiteralPath $runtimeSrc) {
        New-Item -ItemType Directory -Path $devRuntimeBackup -Force | Out-Null
        Move-Item -LiteralPath $runtimeSrc -Destination (Join-Path $devRuntimeBackup $runtimeItem) -Force
        Write-Host "  > 暂存开发态运行数据: build/bin/$runtimeItem"
    }
}
Remove-Item -Path "build/bin" -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item -Path "build/plugins" -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item -Path "build/windows/installer" -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item -Path "bin" -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item -Path "frontend/dist" -Recurse -Force -ErrorAction SilentlyContinue
# 重建 dist 目录（Go embed 需要非空目录，wails build 会覆盖内容）
New-Item -Path "frontend/dist" -ItemType Directory -Force | Out-Null
Set-Content -Path "frontend/dist/.gitkeep" -Value ""
Remove-Item -Path "frontend/.vite" -Recurse -Force
Remove-Item -Path "frontend/node_modules/.cache" -Recurse -Force
Remove-Item -Path "frontend/wailsjs/go/app" -Recurse -Force
Remove-Item -Path "release/data" -Recurse -Force
Remove-Item -Path "release/themes" -Recurse -Force
Remove-Item -Path "release/logs" -Recurse -Force
Write-Host "✓ 构建产物已清理"

# 6. 清理插件目录（仅清理会被打进发布包的 release/plugins，避免打包后显示"已安装"）
#    项目根 plugins 若存在，是开发态真实安装目录（便携版按 exe 所在目录存放），
#    打包产物只收集 release/ 内容，不会带入它，故不删除，避免清空本地插件库。
Write-Host "`n--- 清理插件目录 ---" -ForegroundColor Yellow
Remove-Item -Path "release/plugins" -Recurse -Force
Write-Host "✓ 插件目录已清理"

# 7. 删除系统杂项文件（仅项目根）
Write-Host "`n--- 删除系统杂项 ---" -ForegroundColor Yellow
Get-ChildItem -LiteralPath $root -File -Force -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -in @(".DS_Store", "Thumbs.db", "desktop.ini") } |
    Remove-Item -Force -ErrorAction SilentlyContinue
Write-Host "✓ 系统杂项已清理"

Write-Host "`n=== 清理完成 ===" -ForegroundColor Green
