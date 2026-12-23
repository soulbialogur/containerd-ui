$ErrorActionPreference = 'Stop'

$projectDir = $PSScriptRoot
$buildDir = Join-Path $env:TEMP "ContainerdUI-offline-installer-$([Guid]::NewGuid().ToString('N'))"
$buildPackageDir = Join-Path $buildDir 'wsl-installer'
$assetsDir = Join-Path $buildPackageDir 'assets'
$embeddedImage = Join-Path $assetsDir 'alpine-wsl-rootfs.tar.gz'
$baseArchive = Join-Path $buildDir 'alpine-minirootfs.tar.gz'
$baseChecksum = "$baseArchive.sha256"
$baseTar = Join-Path $buildDir 'alpine-minirootfs.tar'
$imageTar = Join-Path $buildDir 'alpine-containerdui.tar'
$outputArchive = Join-Path $buildDir 'alpine-containerdui.tar.gz'
$distDir = Join-Path $projectDir 'dist'
$outputExe = Join-Path $distDir 'Alpine-ContainerdUI-Setup.exe'
$alpineVersion = '3.24.2'
$alpineReleaseDir = "https://dl-cdn.alpinelinux.org/alpine/v3.24/releases/x86_64"
$archiveName = "alpine-minirootfs-$alpineVersion-x86_64.tar.gz"
$builderDistro = "Alpine-ContainerdUI-Build-$([Guid]::NewGuid().ToString('N').Substring(0, 8))"
$builderInstallDir = Join-Path $buildDir 'wsl-root'
$builderImported = $false

function Invoke-CheckedCommand {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [Parameter(Mandatory = $true)][string[]]$Arguments
    )

    & $FilePath @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$FilePath exited with code $LASTEXITCODE"
    }
}

function Expand-GzipFile {
    param([string]$SourcePath, [string]$DestinationPath)
    $inputStream = [System.IO.File]::OpenRead($SourcePath)
    $gzipStream = [System.IO.Compression.GZipStream]::new(
        $inputStream,
        [System.IO.Compression.CompressionMode]::Decompress
    )
    $outputStream = [System.IO.File]::Create($DestinationPath)
    try {
        $gzipStream.CopyTo($outputStream)
    }
    finally {
        $outputStream.Dispose()
        $gzipStream.Dispose()
        $inputStream.Dispose()
    }
}

function Compress-GzipFile {
    param([string]$SourcePath, [string]$DestinationPath)
    $inputStream = [System.IO.File]::OpenRead($SourcePath)
    $outputStream = [System.IO.File]::Create($DestinationPath)
    $gzipStream = [System.IO.Compression.GZipStream]::new(
        $outputStream,
        [System.IO.Compression.CompressionLevel]::Optimal,
        $true
    )
    try {
        $inputStream.CopyTo($gzipStream)
    }
    finally {
        $gzipStream.Dispose()
        $outputStream.Dispose()
        $inputStream.Dispose()
    }
}

if (-not [Environment]::Is64BitOperatingSystem) {
    throw '64-bit Windows is required to build the installer.'
}
if (-not (Get-Command go.exe -ErrorAction SilentlyContinue)) {
    throw 'Go was not found in PATH. Install Go 1.26.5 or newer.'
}

$goVersion = (& go.exe version)
if ($LASTEXITCODE -ne 0) {
    throw 'Could not determine the Go version.'
}
if ($goVersion -notmatch 'go([0-9]+)\.([0-9]+)\.([0-9]+)') {
    throw "Could not parse Go version: $goVersion"
}
$goMajor = [int]$Matches[1]
$goMinor = [int]$Matches[2]
$goPatch = [int]$Matches[3]
if (($goMajor -lt 1) -or (($goMajor -eq 1) -and ($goMinor -lt 26)) -or (($goMajor -eq 1) -and ($goMinor -eq 26) -and ($goPatch -lt 5))) {
    throw "Go 1.26.5 or newer is required; found $goVersion"
}

New-Item -ItemType Directory -Force -Path $buildDir, $assetsDir, $distDir | Out-Null
if (Test-Path $embeddedImage) {
    throw "The generated embed file unexpectedly exists: $embeddedImage"
}

try {
    Write-Host "Downloading Alpine minirootfs $alpineVersion..."
    Invoke-CheckedCommand 'curl.exe' @(
        '--fail', '--location', '--retry', '3',
        "$alpineReleaseDir/$archiveName",
        '--output', $baseArchive
    )
    Invoke-CheckedCommand 'curl.exe' @(
        '--fail', '--location', '--retry', '3',
        "$alpineReleaseDir/$archiveName.sha256",
        '--output', $baseChecksum
    )

    $expectedHash = ((Get-Content -Raw $baseChecksum) -split '\s+')[0].ToLowerInvariant()
    $actualHash = (Get-FileHash -Algorithm SHA256 $baseArchive).Hash.ToLowerInvariant()
    if ($expectedHash -ne $actualHash) {
        throw "Alpine minirootfs SHA256 mismatch: expected $expectedHash, got $actualHash"
    }

    Expand-GzipFile $baseArchive $baseTar
    $existingDistros = (& wsl.exe --list --quiet) -join "`n"
    if ($LASTEXITCODE -ne 0) {
        throw 'WSL2 is unavailable. Install WSL2 before building the installer.'
    }
    if ($existingDistros -match [regex]::Escape($builderDistro)) {
        throw "The temporary WSL distro name is already in use: $builderDistro"
    }

    Write-Host 'Importing a temporary Alpine distro to prepare the image...'
    Invoke-CheckedCommand 'wsl.exe' @(
        '--import', $builderDistro, $builderInstallDir, $baseTar, '--version', '2'
    )
    $builderImported = $true

    $setupScript = @'
set -eu
cat > /etc/apk/repositories <<'EOF'
https://dl-cdn.alpinelinux.org/alpine/v3.24/main
https://dl-cdn.alpinelinux.org/alpine/v3.24/community
EOF
apk update
apk add --no-cache ca-certificates containerd containerd-openrc nerdctl buildkit cni-plugins doas socat openrc curl jq
tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT
install_release_tool() {
    repo="$1"
    tag="$2"
    asset="$3"
    destination="$4"
    release="$(curl -fsSL --retry 3 --retry-all-errors "https://api.github.com/repos/$repo/releases/tags/$tag")"
    asset_data="$(printf '%s' "$release" | jq -er --arg name "$asset" '.assets[] | select(.name == $name) | [.browser_download_url, .digest] | @tsv')"
    url="$(printf '%s' "$asset_data" | cut -f1)"
    digest="$(printf '%s' "$asset_data" | cut -f2)"
    case "$digest" in sha256:*) digest="${digest#sha256:}" ;; *) echo "Missing SHA-256 for $asset" >&2; return 1 ;; esac
    archive="$tmpdir/$asset"
    curl -fsSL --retry 3 --retry-all-errors "$url" -o "$archive"
    printf '%s  %s\n' "$digest" "$archive" | sha256sum -c -
    tar -xzf "$archive" -C "$destination"
}
mkdir -p /usr/local/bin /usr/local
install_release_tool containerd/nerdctl v2.4.0 nerdctl-2.4.0-linux-amd64.tar.gz /usr/local/bin
install_release_tool moby/buildkit v0.33.0 buildkit-v0.33.0.linux-amd64.tar.gz /usr/local
apk add --no-cache mesa-dev pkgconf
apk add --no-cache go mingw-w64-gcc
mkdir -p /etc/containerd
containerd config default > /etc/containerd/config.toml
rc-update add containerd default
touch /etc/doas.conf
grep -q '^permit nopass root$' /etc/doas.conf || printf '%s\n' 'permit nopass root' >> /etc/doas.conf
chmod 0400 /etc/doas.conf
cat > /etc/wsl.conf <<'EOF'
[boot]
command=mkdir -p /run/openrc && touch /run/openrc/softlevel && /sbin/rc-service containerd start

[user]
default=root
EOF
containerd --version
nerdctl --version
buildctl --version
test -x /etc/init.d/containerd
command -v rc-update
doas -n true
go version
x86_64-w64-mingw32-gcc --version
test -f /usr/include/GL/gl.h
test -f /usr/x86_64-w64-mingw32/include/GL/gl.h
printf '%s\n' '#include <windows.h>' '#include <GL/gl.h>' 'int main(void) { glClear(GL_COLOR_BUFFER_BIT); return 0; }' > "$tmpdir/opengl-smoke.c"
x86_64-w64-mingw32-gcc "$tmpdir/opengl-smoke.c" -o "$tmpdir/opengl-smoke.exe" -lopengl32 -lgdi32
'@

    Write-Host 'Installing OpenRC and containerd/nerdctl/BuildKit...'
    $setupScript = $setupScript -replace "`r", ''
    $setupCommand = 'printf %s ' + [Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($setupScript)) + ' | base64 -d | sh'
    Invoke-CheckedCommand 'wsl.exe' @(
        '--distribution', $builderDistro, '--user', 'root', '--exec', 'sh', '-lc', $setupCommand
    )

    Write-Host 'Exporting the prepared Alpine image...'
    Invoke-CheckedCommand 'wsl.exe' @('--terminate', $builderDistro)
    $smokeScript = 'i=0; while [ "$i" -lt 30 ]; do if nerdctl info >/dev/null 2>&1; then echo "containerd is ready"; nerdctl info; exit 0; fi; sleep 1; i=$((i + 1)); done; rc-service containerd status; nerdctl info'
    $smokeScript = $smokeScript -replace "`r", ''
    $smokeCommand = 'printf %s ' + [Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($smokeScript)) + ' | base64 -d | sh'
    Invoke-CheckedCommand 'wsl.exe' @(
        '--distribution', $builderDistro, '--user', 'root', '--exec', 'sh', '-lc',
        $smokeCommand
    )
    Invoke-CheckedCommand 'wsl.exe' @('--terminate', $builderDistro)
    Invoke-CheckedCommand 'wsl.exe' @('--export', $builderDistro, $imageTar)
    Compress-GzipFile $imageTar $outputArchive

    Copy-Item -LiteralPath (Join-Path $projectDir 'cmd\wsl-installer\main.go') -Destination $buildPackageDir
    Copy-Item -LiteralPath (Join-Path $projectDir 'cmd\wsl-installer\assets\README.txt') -Destination $assetsDir
    Copy-Item -LiteralPath $outputArchive -Destination $embeddedImage
    Write-Host 'Building the standalone installer...'
    $previousModuleMode = $env:GO111MODULE
    $env:GO111MODULE = 'off'
    Push-Location $buildPackageDir
    try {
        Invoke-CheckedCommand 'go.exe' @(
            'build', '-trimpath', '-ldflags', '-s -w',
            '-o', $outputExe, 'main.go'
        )
    }
    finally {
        Pop-Location
        if ($null -eq $previousModuleMode) {
            Remove-Item Env:\GO111MODULE -ErrorAction SilentlyContinue
        }
        else {
            $env:GO111MODULE = $previousModuleMode
        }
    }
}
finally {
    $removeBuildDir = $true
    if ($builderImported) {
        & wsl.exe --terminate $builderDistro
        & wsl.exe --unregister $builderDistro
        if ($LASTEXITCODE -ne 0) {
            Write-Warning "Could not automatically unregister the temporary WSL distro $builderDistro."
            $removeBuildDir = $false
        }
    }
    if ($removeBuildDir -and (Test-Path $buildDir)) {
        Remove-Item -LiteralPath $buildDir -Recurse -Force
    }
}

if (-not (Test-Path $outputExe)) {
    throw "The installer was not built: $outputExe"
}
Get-Item $outputExe | Select-Object FullName, Length
