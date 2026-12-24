# Build the same distributions as the release workflow, using the local Android key.
[CmdletBinding()]
param(
    [ValidatePattern('^(0|[1-9][0-9]{0,3})(\.(0|[1-9][0-9]{0,2})){2}$')]
    [string]$Version = '1.0.2',
    [switch]$Offline,
    [switch]$CreateKey
)
$ErrorActionPreference = 'Stop'

function Invoke-BuildTool {
    param([string]$Program)
    & $Program @args
    if ($LASTEXITCODE -ne 0) { throw "$Program failed with exit code $LASTEXITCODE." }
}

function Publish-Distributions {
    param($Stage, $Destination, $Names)
    New-Item -ItemType Directory -Force -Path $Destination | Out-Null
    $changed = @()
    try {
        foreach ($name in $Names) {
            $source = Join-Path $Stage $name
            $target = Join-Path $Destination $name
            if (Test-Path -LiteralPath $target) {
                if ((Get-FileHash -LiteralPath $target).Hash -eq (Get-FileHash -LiteralPath $source).Hash) { continue }
                # A running Windows executable can be renamed even when overwriting it fails.
                [IO.File]::Move($target, (Join-Path $Stage "old-$name"))
            }
            $changed += $name
            [IO.File]::Move($source, $target)
        }
    } catch {
        foreach ($name in $changed) {
            $target = Join-Path $Destination $name
            $old = Join-Path $Stage "old-$name"
            if (Test-Path -LiteralPath $target) { [IO.File]::Move($target, (Join-Path $Stage $name)) }
            if (Test-Path -LiteralPath $old) { [IO.File]::Move($old, $target) }
        }
        throw
    }
    foreach ($name in $changed) {
        $old = Join-Path $Stage "old-$name"
        if (Test-Path -LiteralPath $old) { Remove-Item -LiteralPath $old -ErrorAction SilentlyContinue }
    }
}

$dist = Join-Path $PSScriptRoot 'dist'
$stage = Join-Path $PSScriptRoot ('.dist-build-' + [guid]::NewGuid().ToString('N'))
$files = @('LanMessenger.exe', 'LanMessenger-arm64.exe', 'LanMessenger.apk', 'THIRD_PARTY_NOTICES.txt')
$outputs = $files + 'SHA256SUMS.txt'
$original = @{}
foreach ($name in 'JAVA_HOME','ANDROID_HOME','GOOS','GOARCH','CGO_ENABLED','GOPROXY','GOTOOLCHAIN','LAN_SIGN_PASSWORD') {
    $original[$name] = [Environment]::GetEnvironmentVariable($name)
}
Push-Location -LiteralPath $PSScriptRoot
try {
    if ([int]$Version.Split('.')[0] -gt 2099) { throw 'Android major version must be at most 2099.' }
    if (!$env:JAVA_HOME) { $env:JAVA_HOME = Join-Path $env:ProgramFiles 'Android\Android Studio\jbr' }
    if (!$env:ANDROID_HOME) { $env:ANDROID_HOME = $env:ANDROID_SDK_ROOT }
    if (!$env:ANDROID_HOME) { $env:ANDROID_HOME = Join-Path $env:LOCALAPPDATA 'Android\Sdk' }
    $tools = Join-Path $env:ANDROID_HOME 'build-tools\36.1.0'
    $go = (Get-Command go.exe -CommandType Application).Source
    foreach ($path in "$env:JAVA_HOME\bin\java.exe", "$tools\apksigner.bat", "$tools\zipalign.exe") {
        if (!(Test-Path -LiteralPath $path)) { throw "Missing $path. Check JAVA_HOME and ANDROID_HOME." }
    }
    $keys = Join-Path $env:USERPROFILE '.android\LanMessenger'
    foreach ($key in 'release.p12','password.dpapi') {
        $exists = Test-Path -LiteralPath (Join-Path $keys $key)
        if ($CreateKey -and $exists) { throw 'A signing identity already exists. Omit -CreateKey.' }
        if (!$CreateKey -and !$exists) { throw "Missing $keys\$key. Restore your signing identity or use -CreateKey for a new app installation." }
    }

    # Keep background build processes from holding the launcher's output pipe open.
    $gradleArgs = @('-p', 'android', '--no-daemon', '--console=plain', '-Pkotlin.compiler.execution.strategy=in-process',
                    'lintDebug', 'assembleRelease', "-PreleaseVersion=$Version")
    if ($Offline) {
        $env:GOPROXY = 'off'
        $env:GOTOOLCHAIN = 'local'
        $gradleArgs += '--offline'
    }
    New-Item -ItemType Directory -Path $stage | Out-Null
    Copy-Item -LiteralPath '.\THIRD_PARTY_NOTICES.txt' -Destination $stage

    Write-Host '[1/5] Running Go tests and vet'
    $env:GOOS = 'windows'
    $env:CGO_ENABLED = '0'
    $hostArch = Invoke-BuildTool $go env GOHOSTARCH
    $env:GOARCH = $hostArch
    Invoke-BuildTool $go test -count=1 ./...
    Invoke-BuildTool $go vet ./...

    Write-Host '[2/5] Building Windows x64 and ARM64'
    foreach ($arch in 'amd64','arm64') {
        $env:GOARCH = $arch
        $exe = if ($arch -eq 'amd64') { 'LanMessenger.exe' } else { 'LanMessenger-arm64.exe' }
        Invoke-BuildTool $go build -trimpath -ldflags '-H=windowsgui -s -w' -o (Join-Path $stage $exe) .
    }
    $env:GOARCH = $hostArch

    Write-Host "[3/5] Running Android lint and building APK $Version"
    Invoke-BuildTool '.\android\gradlew.bat' @gradleArgs
    Write-Host '[4/5] Signing and checking the Android APK'
    & .\android\sign.ps1 -OutputDirectory $stage -CreateKey:$CreateKey
    $alignArgs = @('-c', '-P', '16', '4', (Join-Path $stage 'LanMessenger.apk'))
    Invoke-BuildTool "$tools\zipalign.exe" @alignArgs

    Write-Host '[5/5] Generating SHA-256 checksums and updating dist'
    $lines = foreach ($name in $files) {
        $hash = Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $stage $name)
        $hash.Hash.ToLowerInvariant() + '  ' + $name
    }
    [IO.File]::WriteAllText((Join-Path $stage 'SHA256SUMS.txt'), ($lines -join "`n") + "`n", [Text.Encoding]::ASCII)
    Publish-Distributions $stage $dist $outputs
    Write-Host "Build complete in $dist"
    Get-ChildItem -LiteralPath $dist | Where-Object { $_.Name -in $outputs } | Format-Table Name, Length
} finally {
    foreach ($name in $original.Keys) { [Environment]::SetEnvironmentVariable($name, $original[$name]) }
    Pop-Location
    if (Test-Path -LiteralPath $stage) {
        foreach ($name in $outputs) { Remove-Item -LiteralPath (Join-Path $stage $name) -ErrorAction SilentlyContinue }
        if (Get-ChildItem -LiteralPath $stage -Force) {
            Write-Warning "Previous files retained in $stage. Check them after closing LanMessenger."
        } else {
            [IO.Directory]::Delete($stage)
        }
    }
}
