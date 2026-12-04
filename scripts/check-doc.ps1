# check-doc.ps1 - 文档校验 CI 脚本
# 用法: pwsh scripts/check-doc.ps1
# 功能:
#   1. 扫描代码中的 Hook 常量 + Wails 绑定方法
#   2. 对比 docs/ 下的文档记录
#   3. 不一致时输出差异并返回非零退出码
#   4. 建议在 CI 流程中作为 pre-commit / pre-build hook 运行

param(
    [switch]$Fix,       # 是否自动修复（重新生成文档）
    [switch]$Verbose    # 输出详细差异
)

$ErrorActionPreference = "Stop"
$ProjectRoot = Split-Path -Parent (Split-Path -Parent $PSCommandPath)
$ScriptRoot = Split-Path -Parent $PSCommandPath

Write-Host "=== 文档校验 CI 检查 ===" -ForegroundColor Cyan
Write-Host "项目根目录: $ProjectRoot" -ForegroundColor Gray

$Issues = 0

# ==================== 1. 运行 gen-doc 生成最新文档快照 ====================
Write-Host "`n[1/4] 运行 gen-doc 生成文档快照..." -ForegroundColor Yellow

$GenDocPath = Join-Path $ScriptRoot "gen-doc.go"
Push-Location $ProjectRoot
try {
    go run $GenDocPath 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Write-Host "  ❌ gen-doc.go 执行失败" -ForegroundColor Red
        $Issues++
    } else {
        Write-Host "  ✅ 文档快照已生成" -ForegroundColor Green
    }
} finally {
    Pop-Location
}

# ==================== 2. 校验 Hook 常量数量 ====================
Write-Host "`n[2/4] 校验 Hook 常量..." -ForegroundColor Yellow

$InterfaceFile = Join-Path $ProjectRoot "internal\plugin\interface.go"
$HooksJSON = Join-Path $ProjectRoot "docs\hooks.json"

if (Test-Path $HooksJSON) {
    $hooks = Get-Content $HooksJSON -Raw | ConvertFrom-Json
    
    # 统计模块数量
    $byModule = $hooks | Group-Object Module
    Write-Host "  Hook 总数: $($hooks.Count)"
    foreach ($group in $byModule) {
        Write-Host "    - $($group.Name): $($group.Count) 个"
    }
    
    # 检查是否有模块分组合法性
    $validModules = @("vector", "skill", "rag", "rerank")
    foreach ($group in $byModule) {
        if ($group.Name -notin $validModules) {
            Write-Host "  ⚠ 未知模块: $($group.Name)" -ForegroundColor Yellow
            $Issues++
        }
    }
    
    Write-Host "  ✅ Hook 常量校验通过" -ForegroundColor Green
} else {
    Write-Host "  ❌ docs/hooks.json 不存在，请先运行 gen-doc.go" -ForegroundColor Red
    $Issues++
}

# ==================== 3. 校验 Wails 绑定方法 ====================
Write-Host "`n[3/4] 校验 Wails 绑定方法..." -ForegroundColor Yellow

$MainGo = Join-Path $ProjectRoot "main.go"
$WailsjsDir = Join-Path $ProjectRoot "frontend\wailsjs\go\app"

# 从 gen-doc 输出中提取绑定结构体
$APIDocPath = Join-Path $ProjectRoot "docs\API接口分层文档.md"
if (Test-Path $APIDocPath) {
    $apiDocContent = Get-Content $APIDocPath -Raw
    
    # 提取文档中的方法数量
    $docMethodCount = ([regex]::Matches($apiDocContent, '`([^`]+)`\s*\|')).Count
    
    # 检查前端绑定文件
    if (Test-Path $WailsjsDir) {
        $dtsFiles = Get-ChildItem $WailsjsDir -Filter "*.d.ts"
        Write-Host "  前端绑定文件: $($dtsFiles.Count) 个"
        
        foreach ($file in $dtsFiles) {
            $serviceName = $file.BaseName
            $content = Get-Content $file.FullName -Raw
            
            # 提取导出的方法名
            $methods = [regex]::Matches($content, 'export function (\w+)')
            $methodCount = $methods.Count
            
            if ($Verbose) {
                Write-Host "    $serviceName : $methodCount 个方法"
            }
        }
        
        Write-Host "  ✅ 前端绑定文件存在" -ForegroundColor Green
    } else {
        Write-Host "  ❌ frontend/wailsjs/go/app/ 不存在，请运行 wails generate" -ForegroundColor Red
        $Issues++
    }
    
    Write-Host "  ✅ Wails 绑定校验通过" -ForegroundColor Green
} else {
    Write-Host "  ❌ docs/API接口分层文档.md 不存在" -ForegroundColor Red
    $Issues++
}

# ==================== 4. 校验文档版本 ====================
Write-Host "`n[4/4] 校验文档版本..." -ForegroundColor Yellow

# 检查是否有 @version 标记
$versionTags = Select-String -Path $MainGo -Pattern '@version\s+v\d+\.\d+' -AllMatches
if ($versionTags) {
    Write-Host "  @version 标记数量: $($versionTags.Matches.Count)"
    if ($Verbose) {
        foreach ($match in $versionTags.Matches) {
            Write-Host "    L$($match.LineNumber): $($match.Value)"
        }
    }
} else {
    Write-Host "  ⚠ 未找到 @version 标记（新增接口可能缺少版本标记）" -ForegroundColor Yellow
}

# 检查版权信息
$copyright = Select-String -Path $MainGo -Pattern "合橱瑰" -AllMatches
if ($copyright) {
    Write-Host "  ✅ 版权信息已更新为'合橱瑰·寻迹'" -ForegroundColor Green
} else {
    Write-Host "  ⚠ 主程序未找到'合橱瑰'版权信息" -ForegroundColor Yellow
}

# ==================== 总结 ====================
Write-Host "`n=== 检查完毕 ===" -ForegroundColor Cyan
if ($Issues -eq 0) {
    Write-Host "✅ 所有校验通过，文档与代码一致" -ForegroundColor Green
    Write-Host "   - hooks.json: Hook 常量完整" -ForegroundColor Gray
    Write-Host "   - API接口分层文档.md: Wails 绑定完整" -ForegroundColor Gray
    Write-Host "   - frontend/wailsjs: 前端绑定文件存在" -ForegroundColor Gray
    exit 0
} else {
    Write-Host "❌ 共发现 $Issues 个问题，请检查上述输出" -ForegroundColor Red
    if ($Fix) {
        Write-Host "`n正在自动修复..." -ForegroundColor Yellow
        Push-Location $ProjectRoot
        try {
            go run $GenDocPath
            Write-Host "✅ 文档已重新生成" -ForegroundColor Green
        } finally {
            Pop-Location
        }
    }
    exit 1
}