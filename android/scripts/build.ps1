# Builds the EBCache Android TV APK up to the point where only a real TV is needed.
# Requirements (set as environment variables or put on PATH):
#   JAVA_HOME            JDK 17
#   ANDROID_HOME         Android SDK (platform-tools, build-tools;35.0.0, platforms;android-35)
#   ANDROID_NDK_HOME     Android NDK r27c (27.2.12479018)
#   go, gomobile         Go toolchain and gomobile (golang.org/x/mobile/cmd/gomobile)
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File android\scripts\build.ps1
#   powershell -ExecutionPolicy Bypass -File android\scripts\build.ps1 -SkipBind
param(
    [ValidateSet("debug", "release")]
    [string]$Variant = "debug",
    [switch]$SkipBind,
    [switch]$SkipTests,
    [switch]$NoCopy
)

$ErrorActionPreference = "Stop"
$AndroidDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$RepoRoot = (Resolve-Path (Join-Path $AndroidDir "..")).Path

function Get-ShortPath([string]$Path) {
    if ([string]::IsNullOrWhiteSpace($Path)) { return $Path }
    if ($Path -notmatch '\s') { return $Path }
    $short = (& cmd.exe /c "for %I in (`"$Path`") do @echo %~sI" 2>$null | Select-Object -First 1)
    if ($short) {
        $short = $short.Trim()
        if ($short -and $short -notmatch '\s') { return $short }
    }
    throw "Path contains spaces and cannot be shortened: $Path`nUse a path without spaces or map a drive with subst."
}

if (-not $env:JAVA_HOME) { throw "JAVA_HOME is not set (JDK 17 required)." }
if (-not $env:ANDROID_HOME) { throw "ANDROID_HOME is not set." }
if (-not $env:ANDROID_NDK_HOME) { throw "ANDROID_NDK_HOME is not set." }
if (-not (Test-Path -LiteralPath (Join-Path $env:ANDROID_HOME "platforms\android-35"))) {
    throw "Android SDK platform 35 is missing under ANDROID_HOME."
}
if (-not (Test-Path -LiteralPath (Join-Path $env:ANDROID_HOME "build-tools\35.0.0"))) {
    throw "Android SDK build-tools 35.0.0 is missing under ANDROID_HOME."
}

$goCmd = Get-Command go -ErrorAction SilentlyContinue
$gomobileCmd = Get-Command gomobile -ErrorAction SilentlyContinue
if (-not $goCmd) { throw "go is not on PATH." }
if (-not $SkipBind -and -not $gomobileCmd) { throw "gomobile is not on PATH." }

$jdk = Get-ShortPath $env:JAVA_HOME
$sdk = Get-ShortPath $env:ANDROID_HOME
$ndk = Get-ShortPath $env:ANDROID_NDK_HOME
$goBin = Get-ShortPath (Split-Path $goCmd.Source -Parent)
$env:JAVA_HOME = $jdk
$env:ANDROID_HOME = $sdk
$env:ANDROID_SDK_ROOT = $sdk
$env:ANDROID_NDK_HOME = $ndk
$env:Path = "$goBin;$jdk\bin;$sdk\platform-tools;$env:Path"

if (-not $SkipBind) {
    $aarDir = Join-Path $AndroidDir "app\libs"
    New-Item -ItemType Directory -Force -Path $aarDir | Out-Null
    Push-Location (Join-Path $AndroidDir "bind")
    try {
        Write-Host "[1/3] gomobile bind (android/arm64 + android/arm, API 24+)..."
        & $gomobileCmd.Source bind -target "android/arm64,android/arm" -androidapi 24 `
            -javapkg com.ebcache -o (Join-Path $aarDir "ebcache.aar") .
        if ($LASTEXITCODE -ne 0) { throw "gomobile bind failed ($LASTEXITCODE)." }
    } finally {
        Pop-Location
    }
}
$shortAndroidDir = Get-ShortPath $AndroidDir

Push-Location $shortAndroidDir
try {
    $tasks = @()
    if (-not $SkipTests) { $tasks += "testDebugUnitTest" }
    $tasks += if ($Variant -eq "release") { "assembleRelease" } else { "assembleDebug" }
    Write-Host "[2/3] gradlew $($tasks -join ' ')"
    & .\gradlew.bat @tasks --no-daemon --console=plain
    if ($LASTEXITCODE -ne 0) { throw "Gradle build failed ($LASTEXITCODE)." }
} finally {
    Pop-Location
}

if (-not $NoCopy) {
    $apk = if ($Variant -eq "release") {
        Join-Path $AndroidDir "app\build\outputs\apk\release\app-release-unsigned.apk"
    } else {
        Join-Path $AndroidDir "app\build\outputs\apk\debug\app-debug.apk"
    }
    if (-not (Test-Path -LiteralPath $apk)) { throw "APK not found: $apk" }
    $dist = Join-Path $RepoRoot "dist"
    New-Item -ItemType Directory -Force -Path $dist | Out-Null
    $name = if ($Variant -eq "release") { "EBCache-v0.3.0-release-unsigned.apk" } else { "EBCache-v0.3.0-debug.apk" }
    Copy-Item -LiteralPath $apk -Destination (Join-Path $dist $name) -Force
    Write-Host "[3/3] APK: $(Join-Path $dist $name)"
}
Write-Host "Done."