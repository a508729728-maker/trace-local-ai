# MSIX 打包脚本
# 前置条件：
#   1. Windows SDK (含 MakeAppx.exe) - 通常位于 C:\Program Files (x86)\Windows Kits\10\bin\
#   2. Go 环境 + Wails CLI
#   3. 安装 Wails: go install github.com/wailsapp/wails/v2/cmd/wails@latest
#
# 使用方式：
#   .\msix\build-msix.ps1
#   .\msix\build-msix.ps1 -Version "0.5.0"

param(
    [string]$Version = "0.4.6"
)

$ErrorActionPreference = "Stop"
$rootDir = Split-Path -Parent $PSScriptRoot
$msixDir = Join-Path $rootDir "msix"
$releaseDir = Join-Path $rootDir "release"
$packageDir = Join-Path $msixDir "package"
$assetsDir = Join-Path $packageDir "Assets"
$appName = "hechugui-xunji"
$packageName = "Hechugui.Xunji"

Write-Host "===== MSIX 打包脚本 =====" -ForegroundColor Cyan
Write-Host "应用名称: $appName" 
Write-Host "版本号: $Version"
Write-Host ""

# ==================== Step 1: 检查已有构建产物 ====================
Write-Host "[1/5] 检查构建产物..." -ForegroundColor Yellow
$exePath = Join-Path $releaseDir "$appName.exe"
if (-not (Test-Path $exePath)) {
    Write-Host "  未找到 $exePath，请先运行 scripts\build.ps1 构建便携版" -ForegroundColor Red
    exit 1
}
$exeInfo = Get-Item $exePath
Write-Host "  找到构建产物: $exePath ($([math]::Round($exeInfo.Length / 1MB, 1)) MB)" -ForegroundColor Green

# ==================== Step 2: 准备 MSIX 包目录结构 ====================
Write-Host "[2/5] 准备包目录结构..." -ForegroundColor Yellow

# 清理旧目录
if (Test-Path $packageDir) {
    Remove-Item -Recurse -Force $packageDir
}
New-Item -ItemType Directory -Force -Path $assetsDir | Out-Null

# 复制可执行文件及依赖
Copy-Item "$releaseDir\$appName.exe" $packageDir -Force

# 复制 onnxruntime.dll（如果存在）
$onnxDll = Join-Path $releaseDir "onnxruntime.dll"
if (Test-Path $onnxDll) {
    Copy-Item $onnxDll $packageDir -Force
    Write-Host "  已复制 onnxruntime.dll" -ForegroundColor Green
}

# 复制前端资源（如果 Wails 构建产物包含前端资源目录）
$frontendDist = Join-Path $rootDir "frontend\dist"
if (Test-Path $frontendDist) {
    Write-Host "  前端资源已嵌入可执行文件（Wails embed），无需额外复制"
}

# 复制清单文件
Copy-Item "$msixDir\AppxManifest.xml" $packageDir -Force

# ==================== Step 3: 生成图标资源 ====================
Write-Host "[3/5] 生成图标资源..." -ForegroundColor Yellow

$iconSource = Join-Path $rootDir "build\appicon.png"
if (-not (Test-Path $iconSource)) {
    Write-Host "  警告: 未找到 appicon.png，使用占位图标" -ForegroundColor DarkYellow
    # 创建一个简单的占位图标
    $iconSource = $null
}

# MSIX 需要的图标尺寸
$iconSizes = @{
    "StoreLogo.png"          = @(50, 50)
    "Square44x44Logo.png"    = @(44, 44)
    "Square150x150Logo.png"  = @(150, 150)
    "Wide310x150Logo.png"    = @(310, 150)
    "SplashScreen.png"       = @(620, 300)
}

# 尝试使用 .NET 的 System.Drawing 来生成图标
$useNetDrawing = $true
try {
    Add-Type -AssemblyName System.Drawing -ErrorAction Stop
} catch {
    $useNetDrawing = $false
    Write-Host "  警告: System.Drawing 不可用，将跳过图标生成" -ForegroundColor DarkYellow
    Write-Host "  请手动将以下图标放入 $assetsDir :" -ForegroundColor DarkYellow
    foreach ($name in $iconSizes.Keys) {
        $size = $iconSizes[$name]
        Write-Host "    $name (${size[0]}x${size[1]})"
    }
}

if ($useNetDrawing -and $iconSource) {
    $srcImage = [System.Drawing.Image]::FromFile($iconSource)
    foreach ($name in $iconSizes.Keys) {
        $size = $iconSizes[$name]
        $destPath = Join-Path $assetsDir $name
        $bitmap = New-Object System.Drawing.Bitmap($size[0], $size[1])
        $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
        $graphics.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
        $graphics.DrawImage($srcImage, 0, 0, $size[0], $size[1])
        $graphics.Dispose()
        $bitmap.Save($destPath, [System.Drawing.Imaging.ImageFormat]::Png)
        $bitmap.Dispose()
        Write-Host "  已生成 $name (${size[0]}x${size[1]})" -ForegroundColor Green
    }
    $srcImage.Dispose()
}

# ==================== Step 4: 打包 MSIX ====================
Write-Host "[4/5] 打包 MSIX..." -ForegroundColor Yellow

# 查找 MakeAppx.exe
$makeAppxPaths = @(
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.22621.0\x64\MakeAppx.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.22000.0\x64\MakeAppx.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.19041.0\x64\MakeAppx.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.18362.0\x64\MakeAppx.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.17763.0\x64\MakeAppx.exe"
)

$makeAppx = $null
foreach ($path in $makeAppxPaths) {
    if (Test-Path $path) {
        $makeAppx = $path
        break
    }
}

# 尝试从 PATH 查找
if (-not $makeAppx) {
    $found = Get-Command "MakeAppx.exe" -ErrorAction SilentlyContinue
    if ($found) {
        $makeAppx = $found.Source
    }
}

if (-not $makeAppx) {
    Write-Host "  错误: 未找到 MakeAppx.exe" -ForegroundColor Red
    Write-Host "  请安装 Windows SDK: https://developer.microsoft.com/windows/downloads/windows-sdk/" -ForegroundColor Red
    Write-Host "  或从 https://go.microsoft.com/fwlink/?linkid=2157752 下载 MSIX Packaging Tool" -ForegroundColor Red
    exit 1
}

Write-Host "  使用 MakeAppx: $makeAppx" -ForegroundColor Green

# 生成 MSIX 包名（格式: Name_Version_Architecture.msix）
$msixFileName = "$packageName`_$Version`_x64.msix"
$msixOutput = Join-Path $msixDir $msixFileName

# 打包
$makeAppxArgs = @(
    "pack",
    "/d", $packageDir,
    "/p", $msixOutput,
    "/o"  # 覆盖已存在文件
)

Write-Host "  正在打包..."
& $makeAppx $makeAppxArgs
if ($LASTEXITCODE -ne 0) {
    throw "MakeAppx 打包失败，退出码: $LASTEXITCODE"
}
Write-Host "  打包成功: $msixOutput" -ForegroundColor Green

# ==================== Step 5: 创建自签名证书（仅用于本地测试） ====================
Write-Host "[5/5] 生成安装说明..." -ForegroundColor Yellow

$certPath = Join-Path $msixDir "HechuguiXunji_TemporaryKey.pfx"
$signToolPaths = @(
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.22621.0\x64\SignTool.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.22000.0\x64\SignTool.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.19041.0\x64\SignTool.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.18362.0\x64\SignTool.exe",
    "C:\Program Files (x86)\Windows Kits\10\bin\10.0.17763.0\x64\SignTool.exe"
)

$signTool = $null
foreach ($path in $signToolPaths) {
    if (Test-Path $path) {
        $signTool = $path
        break
    }
}

# 本地测试用自签名证书
if ($signTool) {
    Write-Host "  正在生成自签名证书（本地测试用）..." -ForegroundColor Green
    $cert = New-SelfSignedCertificate -Type Custom -Subject "CN=Hechugui" `
        -KeyUsage DigitalSignature -FriendlyName "Hechugui Xunji Test" `
        -CertStoreLocation "Cert:\CurrentUser\My" `
        -TextExtension @("2.5.29.37={text}1.3.6.1.5.5.7.3.3", "2.5.29.19={text}") `
        -ErrorAction SilentlyContinue

    if ($cert) {
        $certPassword = ConvertTo-SecureString -String "temp123" -Force -AsPlainText
        Export-PfxCertificate -Cert $cert -FilePath $certPath -Password $certPassword | Out-Null
        
        # 签名 MSIX
        & $signTool sign /fd SHA256 /f $certPath /p "temp123" /tr http://timestamp.digicert.com /td SHA256 $msixOutput
        if ($LASTEXITCODE -eq 0) {
            Write-Host "  已使用自签名证书签名（本地测试）" -ForegroundColor Green
        }
    } else {
        Write-Host "  自签名证书生成失败，跳过签名" -ForegroundColor DarkYellow
    }
}

# ==================== 完成 ====================
Write-Host ""
Write-Host "===== MSIX 打包完成 =====" -ForegroundColor Cyan
Write-Host "MSIX 包位置: $msixOutput" -ForegroundColor Green
Write-Host ""
Write-Host "安装说明：" -ForegroundColor Yellow
Write-Host "  1. 本地测试: 双击 $msixFileName 安装" -ForegroundColor White
Write-Host "  2. 若提示证书问题，请在 PowerShell 管理员模式下运行:" -ForegroundColor White
Write-Host "     certutil -addstore root `"$certPath`"" -ForegroundColor Gray
Write-Host "  3. 提交微软商店: 通过 Partner Center 上传，微软会自动签名" -ForegroundColor White
Write-Host ""
Write-Host "微软商店提交流程:" -ForegroundColor Yellow
Write-Host "  1. 注册开发者账号: https://partner.microsoft.com/" -ForegroundColor White
Write-Host "  2. 创建应用，填写应用名称（合橱瑰・寻迹）" -ForegroundColor White
Write-Host "  3. 上传 MSIX 包，填写应用描述、截图等" -ForegroundColor White
Write-Host "  4. 提交审核（通常 1-3 个工作日）" -ForegroundColor White
Write-Host "  5. 注意：提交商店时 Publisher 字段需与 Partner Center 中的 Publisher ID 一致" -ForegroundColor DarkYellow