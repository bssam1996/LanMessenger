# Run after gradlew assembleRelease. Keep the signing identity outside the checkout.
param(
    [switch]$CreateKey,
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '..\dist')
)
$ErrorActionPreference = 'Stop'
$androidHome = $env:ANDROID_HOME
if (!$androidHome) { $androidHome = Join-Path $env:LOCALAPPDATA 'Android\Sdk' }
$signer = Join-Path $androidHome 'build-tools\36.1.0\apksigner.bat'
$keytool = Join-Path $env:JAVA_HOME 'bin\keytool.exe'
$unsigned = Join-Path $PSScriptRoot 'build\outputs\apk\release\LanMessenger-release-unsigned.apk'
$signed = Join-Path $PSScriptRoot 'build\LanMessenger.apk'
$keys = Join-Path $env:USERPROFILE '.android\LanMessenger'
$keystore = Join-Path $keys 'release.p12'
$secret = Join-Path $keys 'password.dpapi'
if (!(Test-Path $unsigned) -or !(Test-Path $signer)) { throw 'Build the release APK and install Build Tools 36.1.0 first.' }
try {
    if ($CreateKey) {
        if ((Test-Path $keystore) -or (Test-Path $secret)) { throw 'A signing identity already exists. Omit -CreateKey.' }
        New-Item -ItemType Directory -Force -Path $keys | Out-Null
        $random = New-Object byte[] 32
        $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
        $rng.GetBytes($random)
        $rng.Dispose()
        $env:LAN_SIGN_PASSWORD = [Convert]::ToBase64String($random)
        $password = ConvertTo-SecureString $env:LAN_SIGN_PASSWORD -AsPlainText -Force
        ConvertFrom-SecureString $password | Set-Content -LiteralPath $secret
        & $keytool -genkeypair -keystore $keystore -storetype PKCS12 -alias lanmessenger -keyalg RSA -keysize 3072 -validity 10950 -dname 'CN=LanMessenger' -storepass:env LAN_SIGN_PASSWORD
        if ($LASTEXITCODE) { throw 'Could not generate signing key.' }
    } else {
        $password = Get-Content -LiteralPath $secret | ConvertTo-SecureString
        $env:LAN_SIGN_PASSWORD = ([Net.NetworkCredential]::new('', $password)).Password
    }
    & $signer sign --ks $keystore --ks-pass env:LAN_SIGN_PASSWORD --ks-key-alias lanmessenger --out $signed $unsigned
    if ($LASTEXITCODE) { throw 'APK signing failed.' }
    & $signer verify --verbose --print-certs $signed
    if ($LASTEXITCODE) { throw 'APK signature verification failed.' }
    New-Item -ItemType Directory -Force -Path $OutputDirectory | Out-Null
    Copy-Item -LiteralPath $signed -Destination (Join-Path $OutputDirectory 'LanMessenger.apk') -Force
} finally {
    Remove-Item Env:LAN_SIGN_PASSWORD -ErrorAction SilentlyContinue
}
