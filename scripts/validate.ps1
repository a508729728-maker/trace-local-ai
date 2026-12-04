<#
.SYNOPSIS
校验发布产物是否符合"全新安装包"标准
#>

$ErrorActionPreference = "Continue"
$exitCode = 0

Write-Host "=== 发布产物校验 ===" -ForegroundColor Cyan

# 1. 检查必需文件（全新安装包：仅含 exe + dll，无插件目录）
Write-Host "`n--- 检查必需文件 ---" -ForegroundColor Yellow
$requiredFiles = @(
    "release/hechugui-xunji.exe",
    "release/onnxruntime.dll"
)

foreach ($file in $requiredFiles) {
    if (Test-Path $file) {
        Write-Host "✓ $file" -ForegroundColor Green
    } else {
        Write-Host "✗ $file - 缺失" -ForegroundColor Red
        $exitCode = 1
    }
}

# 2. 检查禁止文件模式
Write-Host "`n--- 检查禁止文件 ---" -ForegroundColor Yellow
$forbiddenPatterns = @(
    "*.db",
    "*.db-shm",
    "*.db-wal",
    "config.*",
    ".env*",
    "*.log",
    "*.trace",
    "*.dump",
    ".DS_Store",
    "Thumbs.db"
)

$foundForbidden = $false
foreach ($pattern in $forbiddenPatterns) {
    $files = Get-ChildItem -Path "release" -Recurse -Filter $pattern -ErrorAction SilentlyContinue
    if ($files) {
        foreach ($file in $files) {
            Write-Host "✗ $($file.FullName) - 不应存在" -ForegroundColor Red
            $foundForbidden = $true
        }
    }
}

if (-not $foundForbidden) {
    Write-Host "✓ 未发现禁止文件" -ForegroundColor Green
} else {
    $exitCode = 1
}

# 3. 确保无插件目录残留（插件仅在用户安装时运行时创建）
Write-Host "`n--- 检查插件目录残留 ---" -ForegroundColor Yellow
$pluginDirs = @("release/plugins", "release/data", "release/themes", "release/logs")
foreach ($dir in $pluginDirs) {
    if (Test-Path $dir) {
        Write-Host "✗ $dir - 不应存在，插件/数据目录仅在首次运行时动态创建" -ForegroundColor Red
        $exitCode = 1
    } else {
        Write-Host "✓ $dir - 不存在" -ForegroundColor Green
    }
}

Write-Host "`n=== 校验结果 ===" -ForegroundColor Cyan
if ($exitCode -eq 0) {
    Write-Host "✓ 所有校验通过" -ForegroundColor Green
} else {
    Write-Host "✗ 存在校验失败项" -ForegroundColor Red
}

exit $exitCode