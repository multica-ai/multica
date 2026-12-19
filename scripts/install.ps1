# Multica installer for Windows - one command to get started.
#
# Install CLI (default): connects to multica.ai
#   irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
#
# Self-host: starts a local Multica server + installs CLI + configures
#   $env:MULTICA_MODE="local"; irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
#

$ErrorActionPreference = "Stop"

# ---------------------------------------------------------------------------
# Configuration
# ---------------------------------------------------------------------------
$RepoUrl       = "https://github.com/multica-ai/multica.git"
$RepoWebUrl    = "https://github.com/multica-ai/multica"
$DefaultInstallDir = Join-Path $env:USERPROFILE ".multica\server"
$InstallDir    = if ($env:MULTICA_INSTALL_DIR) { $env:MULTICA_INSTALL_DIR } else { $DefaultInstallDir }

# Host ports Compose reported after `up -d`; set by Setup-Server and reused by
# the summary so the health check and the printed URLs cannot diverge.
$script:SelfHostBackendPort  = $null
$script:SelfHostFrontendPort = $null

# Result of Install-Server's health check; the summary reports backend
# readiness from it instead of assuming the stack answered.
$script:SelfHostBackendReady = $false

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------
function Write-Info  { param([string]$Msg) Write-Host "==> $Msg" -ForegroundColor Cyan }
function Write-Ok    { param([string]$Msg) Write-Host "[OK] $Msg" -ForegroundColor Green }
function Write-Warn  { param([string]$Msg) Write-Warning $Msg }
function Write-Fail  { param([string]$Msg) Write-Host "[ERROR] $Msg" -ForegroundColor Red; exit 1 }

function Test-CommandExists {
    param([string]$Name)
    $null -ne (Get-Command $Name -ErrorAction SilentlyContinue)
}

function New-RandomHex {
    param([int]$ByteCount)

    $bytes = New-Object byte[] $ByteCount
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try {
        $rng.GetBytes($bytes)
    } finally {
        $rng.Dispose()
    }
    return -join ($bytes | ForEach-Object { "{0:x2}" -f $_ })
}

# Host port Docker Compose actually published for a service.
#
# This is the only authority. Compose's interpolation gives the calling process
# environment precedence over .env, so an ambient PORT / BACKEND_PORT / API_PORT
# / SERVER_PORT / FRONTEND_PORT moves the published port without touching the
# file. Re-deriving the port from .env alone made the installer probe and print
# a port the stack was never published on (#6145). Must be called from the
# installation directory, after `up -d`.
function Get-ComposePublishedPort {
    param(
        [Parameter(Mandatory = $true)][string]$Service,
        [Parameter(Mandatory = $true)][int]$ContainerPort
    )

    $output = $null
    try {
        $output = docker compose -f docker-compose.selfhost.yml port $Service $ContainerPort 2>$null
    } catch {
        return $null
    }
    if ($LASTEXITCODE -ne 0) {
        return $null
    }

    $line = @($output | Where-Object { $_ }) | Select-Object -Last 1
    if (-not $line) {
        return $null
    }

    $published = ($line -split ":")[-1].Trim()
    if ($published -notmatch '^[0-9]+$') {
        return $null
    }
    return $published
}

# Host port the compose file is configured to publish for a service, resolved by
# Compose itself (`docker compose config`) so it follows the same
# environment-over-.env precedence as `up`. Only used by the occupied-port
# preflight below; $null when Compose cannot resolve it, in which case the
# preflight is skipped and `up` behaves as before. Must be called from the
# installation directory.
function Get-ComposeConfiguredPort {
    param(
        [Parameter(Mandatory = $true)][string]$Service,
        [Parameter(Mandatory = $true)][int]$ContainerPort
    )

    try {
        $output = docker compose -f docker-compose.selfhost.yml config --format json 2>$null
        if ($LASTEXITCODE -ne 0 -or -not $output) {
            return $null
        }
        $config = ($output -join "`n") | ConvertFrom-Json
        foreach ($mapping in @($config.services.$Service.ports)) {
            $published = "$($mapping.published)"
            if ([int]$mapping.target -eq $ContainerPort -and $published -match '^[0-9]+$') {
                return $published
            }
        }
    } catch {
        return $null
    }
    return $null
}

# True when something already accepts connections on 127.0.0.1:<port>, the
# address the self-host stack publishes on.
function Test-HostPortInUse {
    param([Parameter(Mandatory = $true)][int]$Port)

    $client = New-Object System.Net.Sockets.TcpClient
    try {
        $attempt = $client.BeginConnect("127.0.0.1", $Port, $null, $null)
        if (-not $attempt.AsyncWaitHandle.WaitOne(1000)) {
            return $false
        }
        $client.EndConnect($attempt)
        return $true
    } catch {
        return $false
    } finally {
        $client.Close()
    }
}

# Fail before pulling and starting anything when a host port the stack needs is
# already taken, instead of letting Docker abort halfway through `up -d` with
# "port is already allocated" (#883). A port this installation's own running
# stack already publishes is not a conflict: re-running the installer to
# upgrade recreates those containers in place.
function Assert-SelfHostPortsAvailable {
    $checks = @(
        @{ Service = "backend"; ContainerPort = 8080; Setting = "PORT=<free port> in $InstallDir\.env (or BACKEND_PORT / API_PORT / SERVER_PORT if you already set one of those)" }
        @{ Service = "frontend"; ContainerPort = 3000; Setting = "FRONTEND_PORT=<free port> in $InstallDir\.env" }
    )

    foreach ($check in $checks) {
        $port = Get-ComposeConfiguredPort -Service $check.Service -ContainerPort $check.ContainerPort
        if (-not $port) {
            continue
        }
        if ((Get-ComposePublishedPort -Service $check.Service -ContainerPort $check.ContainerPort) -eq $port) {
            continue
        }
        if (Test-HostPortInUse -Port ([int]$port)) {
            Write-Fail "Port $port is already in use on this machine, so the Multica $($check.Service) cannot be published on it.`n  Stop whatever is listening there (see: netstat -ano | findstr :$port),`n  or pick another port: set $($check.Setting)`n  and re-run the installer."
        }
    }
}

# Fail early, with a fix the user can act on, when this machine's Docker Compose
# cannot run the self-host stack. Without this, a missing Compose v2 plugin or a
# Compose release too old for the file's top-level `name:` only surfaces once
# `pull` / `up` runs, as a bare "(root) Additional property name is not allowed"
# (#1401). `config --quiet` validates the file and .env the same way `up` would,
# without contacting the Docker daemon. Must be called from the installation
# directory.
function Assert-ComposeSupportsSelfHost {
    $previousPreference = $ErrorActionPreference
    # Native stderr must be captured, not turned into a terminating error.
    $ErrorActionPreference = "Continue"
    try {
        $version = $null
        try {
            $version = docker compose version 2>$null
        } catch {
            $version = $null
        }
        if ($LASTEXITCODE -ne 0 -or -not $version) {
            Write-Fail "Docker Compose v2 is required, but 'docker compose' is not available.`n  The legacy standalone 'docker-compose' (v1) is not supported.`n  Install or update Docker Desktop:`n    https://docs.docker.com/desktop/install/windows-install/`n  Then re-run the installer."
        }
        $version = (@($version) | Where-Object { $_ } | Select-Object -First 1)

        $failed = $false
        $output = @()
        try {
            $output = @(docker compose -f docker-compose.selfhost.yml config --quiet 2>&1 | ForEach-Object { "$_" })
            $failed = ($LASTEXITCODE -ne 0)
        } catch {
            $output = @("$_")
            $failed = $true
        }
        if (-not $failed) {
            return
        }

        $message = ($output | Where-Object { $_ }) -join "`n  "
        if ($message -match "Additional property") {
            Write-Fail "Your Docker Compose is too old for Multica's docker-compose.selfhost.yml.`n  Found: $version`n  Compose said: $message`n  Update Docker Desktop to the latest release:`n    https://docs.docker.com/desktop/install/windows-install/`n  Then re-run the installer."
        }
        Write-Fail "Docker Compose could not load $InstallDir\docker-compose.selfhost.yml:`n  $message`n  Fix the problem above (for example a malformed line in $InstallDir\.env) and re-run the installer."
    } finally {
        $ErrorActionPreference = $previousPreference
    }
}

# ---------------------------------------------------------------------------
# One Compose project per installation (#7967); the PowerShell counterpart of
# scripts/selfhost-project.sh. docker-compose.selfhost.yml defaults to the
# "multica" project and COMPOSE_PROJECT_NAME (environment, then .env) outranks
# it, so two installations used to share one postgres container and volume.
# Ownership comes from the working_dir label Compose puts on every container.
# All of these must be called from the installation directory.
# ---------------------------------------------------------------------------
$DefaultComposeProject = "multica"

function Get-SelfHostProjectName {
    if ($env:COMPOSE_PROJECT_NAME) {
        return $env:COMPOSE_PROJECT_NAME
    }
    if (Test-Path ".env") {
        $line = Get-Content ".env" | Where-Object { $_ -match '^\s*COMPOSE_PROJECT_NAME\s*=' } | Select-Object -Last 1
        if ($line) {
            # Like Compose: drop an inline " # comment", blanks and quotes.
            $value = (($line -replace '^\s*COMPOSE_PROJECT_NAME\s*=\s*', '') -replace '\s+#.*$', '').Trim().Trim('"', "'")
            if ($value) {
                return $value
            }
        }
    }
    return $DefaultComposeProject
}

function ConvertTo-ComparablePath {
    param([string]$Path)
    return [System.IO.Path]::GetFullPath($Path).TrimEnd('\', '/')
}

# Directories whose containers belong to Compose project $Project. Labels are
# read from `docker inspect` JSON: a --format template needs embedded quotes,
# which Windows PowerShell 5.1 does not pass through to native commands.
function Get-ComposeProjectOwners {
    param([string]$Project)

    $ErrorActionPreference = "Continue"
    try {
        $ids = @(docker ps -a -q --filter "label=com.docker.compose.project=$Project" 2>$null | Where-Object { $_ })
        if ($ids.Count -eq 0) {
            return @()
        }
        $containers = (docker inspect @ids 2>$null) -join "`n" | ConvertFrom-Json
    } catch {
        return @()
    }
    return @($containers | ForEach-Object { $_.Config.Labels.'com.docker.compose.project.working_dir' } |
        Where-Object { $_ } | Sort-Object -Unique)
}

function Get-ForeignComposeOwner {
    param([string]$Project)
    $here = ConvertTo-ComparablePath (Get-Location).ProviderPath
    foreach ($dir in Get-ComposeProjectOwners -Project $Project) {
        # -ne is case-insensitive, like Windows paths.
        if ((ConvertTo-ComparablePath $dir) -ne $here) {
            return $dir
        }
    }
    return $null
}

function Get-DerivedComposeProjectName {
    $here = ConvertTo-ComparablePath (Get-Location).ProviderPath
    $slug = ((Split-Path $here -Leaf).ToLowerInvariant() -replace '[^a-z0-9]+', '-').Trim('-')
    if ($slug.Length -gt 30) {
        $slug = $slug.Substring(0, 30)
    }
    if (-not $slug) {
        $slug = "checkout"
    }
    $hash = [System.Security.Cryptography.SHA256]::Create().ComputeHash([System.Text.Encoding]::UTF8.GetBytes($here.ToLowerInvariant()))
    $sum = -join ($hash[0..3] | ForEach-Object { "{0:x2}" -f $_ })
    return "$DefaultComposeProject-$slug-$sum"
}

# Run right after writing a brand new .env. Keeps "multica" when nothing else
# uses it; otherwise saves a per-installation name in .env and says why.
function Set-SelfHostProjectForNewEnv {
    if ($env:COMPOSE_PROJECT_NAME) {
        return
    }
    $ErrorActionPreference = "Continue"
    $owner = Get-ForeignComposeOwner -Project $DefaultComposeProject
    $volumes = @()
    try {
        $volumes = @(docker volume ls -q --filter "label=com.docker.compose.project=$DefaultComposeProject" 2>$null | Where-Object { $_ })
    } catch {}
    if (-not $owner -and $volumes.Count -eq 0) {
        return
    }

    $name = Get-DerivedComposeProjectName
    Add-Content -Path ".env" -Value @("", '# Set by the installer: the "multica" Compose project was already in use.', "COMPOSE_PROJECT_NAME=$name")

    if ($owner) {
        Write-Info "Another checkout's self-host stack already uses the 'multica' Compose project:"
        Write-Host "      $owner"
    } else {
        Write-Info "Docker already has volumes from an earlier 'multica' Compose stack:"
        Write-Host "      $($volumes -join ' ')"
        Write-Host "    They may hold data from an install whose .env is gone, and are left untouched."
        Write-Host "    To use that data instead, stop this stack, put back the .env that created"
        Write-Host "    those volumes, and start again."
    }
    Write-Host "    This installation gets its own project, '$name' (saved in .env),"
    Write-Host "    which starts with an empty database and uploads volume."
}

# Refuse to start or stop a project whose containers were created from another
# directory: Compose would recreate or remove that stack's containers.
function Assert-SelfHostProjectOwned {
    param([Parameter(Mandatory = $true)][string]$Action)

    $project = Get-SelfHostProjectName
    $owner = Get-ForeignComposeOwner -Project $project
    if (-not $owner) {
        return
    }
    $gone = if (Test-Path $owner) { "" } else { " (no longer exists)" }
    Write-Fail ("Refusing to $($Action): Docker Compose project '$project' belongs to the self-host stack created from:`n  $owner$gone`n`n" +
        "If this installation was moved from there, take the stack over; its database and uploads stay in place:`n" +
        "  cd $InstallDir; docker compose -p $project -f docker-compose.selfhost.yml down`n" +
        "That removes the old containers but keeps the volumes. Then run the installer again.`n`n" +
        "Otherwise manage that stack from its own directory, or give this installation its own project by adding this line to $InstallDir\.env:`n" +
        "  COMPOSE_PROJECT_NAME=$(Get-DerivedComposeProjectName)`n" +
        "A new project starts with an empty database and uploads volume. While the other stack runs, also set free PORT and FRONTEND_PORT values in .env.")
}

function Get-LatestVersion {
    try {
        $release = Invoke-RestMethod -Uri "https://api.github.com/repos/multica-ai/multica/releases/latest" -ErrorAction Stop
        return $release.tag_name
    } catch {
        return $null
    }
}

function Get-SelfHostRef {
    if ($env:MULTICA_SELFHOST_REF) {
        return $env:MULTICA_SELFHOST_REF
    }

    $latest = Get-LatestVersion
    if ($latest) {
        return $latest
    }

    return "main"
}

function Checkout-ServerRef {
    param([string]$Ref)

    if ($Ref -eq "main") {
        git fetch origin main --depth 1 2>$null
        git checkout --force main 2>$null
        git reset --hard origin/main 2>$null
        return
    }

    git fetch origin --tags --force 2>$null
    $tagRef = "refs/tags/$Ref"
    git show-ref --verify --quiet $tagRef 2>$null
    if ($LASTEXITCODE -eq 0) {
        git checkout --force $Ref 2>$null
        return
    }

    git fetch origin $Ref --depth 1 2>$null
    git checkout --force $Ref 2>$null
}

function Pull-OfficialSelfHostImages {
    docker compose -f docker-compose.selfhost.yml pull
    if ($LASTEXITCODE -eq 0) {
        return
    }

    Write-Host ""
    Write-Warn "Official images for the selected self-host channel are not published yet."
    Write-Host "This can happen before the first GHCR release is available."
    Write-Host "From $InstallDir, build from source instead:"
    Write-Host "  docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml up -d --build"
    exit 1
}

function Convert-ToCliArch {
    param([object]$Value)

    if ($null -eq $Value) {
        return $null
    }

    $normalized = "$Value".Trim().ToUpperInvariant()
    switch ($normalized) {
        "9"      { return "amd64" }
        "AMD64"  { return "amd64" }
        "X64"    { return "amd64" }
        "X86_64" { return "amd64" }
        "12"     { return "arm64" }
        "ARM64"  { return "arm64" }
        "AARCH64" { return "arm64" }
        default  { return $null }
    }
}

function Get-WindowsCliArch {
    $signals = @()
    $nativeArchSignalFound = $false

    # Prefer the native processor architecture over the current PowerShell
    # process architecture. This keeps Windows on ARM from being misdetected
    # when PowerShell is running through x64/x86 emulation.
    try {
        if (Get-Command Get-CimInstance -ErrorAction SilentlyContinue) {
            $processorArch = Get-CimInstance -ClassName Win32_Processor -ErrorAction Stop |
                Select-Object -First 1 -ExpandProperty Architecture
            $signals += [pscustomobject]@{ Source = "Win32_Processor.Architecture"; Value = $processorArch }
            $nativeArchSignalFound = $true
        }
    } catch {}

    try {
        if (-not $nativeArchSignalFound -and (Get-Command Get-WmiObject -ErrorAction SilentlyContinue)) {
            $processorArch = Get-WmiObject -Class Win32_Processor -ErrorAction Stop |
                Select-Object -First 1 -ExpandProperty Architecture
            $signals += [pscustomobject]@{ Source = "Win32_Processor.Architecture"; Value = $processorArch }
            $nativeArchSignalFound = $true
        }
    } catch {}

    try {
        $signals += [pscustomobject]@{
            Source = "RuntimeInformation.OSArchitecture"
            Value = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture
        }
    } catch {}

    $signals += [pscustomobject]@{ Source = "PROCESSOR_ARCHITEW6432"; Value = $env:PROCESSOR_ARCHITEW6432 }
    $signals += [pscustomobject]@{ Source = "PROCESSOR_ARCHITECTURE"; Value = $env:PROCESSOR_ARCHITECTURE }

    foreach ($signal in $signals) {
        $arch = Convert-ToCliArch $signal.Value
        if ($arch) {
            return $arch
        }
    }

    $details = ($signals |
        Where-Object { $null -ne $_.Value -and "$($_.Value)".Trim() -ne "" } |
        ForEach-Object { "$($_.Source)=$($_.Value)" }) -join ", "
    if (-not $details) {
        $details = "no architecture signals available"
    }

    Write-Fail "Unsupported Windows architecture ($details). Only x64 and ARM64 are supported."
}

function Get-InstalledCliVersion {
    try {
        $firstLine = multica version 2>$null | Select-Object -First 1
        if ("$firstLine" -match '\b(v?\d+(?:\.\d+)+)\b') {
            $version = $Matches[1]
            if ($version -notlike 'v*') {
                $version = "v$version"
            }
            return $version
        }
    } catch {}

    return $null
}

# ---------------------------------------------------------------------------
# CLI Installation
# ---------------------------------------------------------------------------
function Install-CliBinary {
    Write-Info "Installing Multica CLI from GitHub Releases..."

    if (-not [Environment]::Is64BitOperatingSystem) {
        Write-Fail "Multica requires a 64-bit Windows installation."
    }

    $arch = Get-WindowsCliArch

    $latest = Get-LatestVersion
    if (-not $latest) {
        Write-Fail "Could not determine latest release. Check your network connection."
    }

    $version = $latest.TrimStart('v')
    $url = "https://github.com/multica-ai/multica/releases/download/$latest/multica-cli-$version-windows-$arch.zip"
    $tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) "multica-install"

    if (Test-Path $tmpDir) { Remove-Item $tmpDir -Recurse -Force }
    New-Item -ItemType Directory -Path $tmpDir | Out-Null

    Write-Info "Downloading $url ..."
    try {
        Invoke-WebRequest -Uri $url -OutFile (Join-Path $tmpDir "multica.zip") -UseBasicParsing
    } catch {
        Remove-Item $tmpDir -Recurse -Force
        Write-Fail "Failed to download CLI binary: $_"
    }

    # Verify SHA256 checksum
    $checksumUrl = "https://github.com/multica-ai/multica/releases/download/$latest/checksums.txt"
    try {
        $checksums = Invoke-WebRequest -Uri $checksumUrl -UseBasicParsing -ErrorAction Stop
        $checksumContent = if ($checksums.Content -is [byte[]]) {
            [System.Text.Encoding]::UTF8.GetString($checksums.Content)
        } else {
            [string]$checksums.Content
        }
        $zipFile = Join-Path $tmpDir "multica.zip"
        $actualHash = (Get-FileHash -Path $zipFile -Algorithm SHA256).Hash.ToLower()
        $releaseAsset = "multica-cli-$version-windows-$arch.zip"
        $legacyAsset = "multica_windows_$arch.zip"
        $expectedLine = ($checksumContent -split "`r?`n") |
            Where-Object {
                $_ -match [regex]::Escape($releaseAsset) -or
                $_ -match [regex]::Escape($legacyAsset)
            } |
            Select-Object -First 1
        if ($expectedLine) {
            $expectedHash = ($expectedLine -split "\s+")[0].ToLower()
            if ($actualHash -ne $expectedHash) {
                Remove-Item $tmpDir -Recurse -Force
                Write-Fail "Checksum verification failed. Expected: $expectedHash, Got: $actualHash"
            }
            Write-Ok "Checksum verified"
        } else {
            Write-Warn "Could not find checksum entry for $releaseAsset - skipping verification."
        }
    } catch {
        Write-Warn "Could not download checksums.txt - skipping verification."
    }

    Expand-Archive -Path (Join-Path $tmpDir "multica.zip") -DestinationPath $tmpDir -Force

    $binDir = Join-Path $env:USERPROFILE ".multica\bin"
    if (-not (Test-Path $binDir)) {
        New-Item -ItemType Directory -Path $binDir -Force | Out-Null
    }

    $exeSrc = Join-Path $tmpDir "multica.exe"
    if (-not (Test-Path $exeSrc)) {
        $exeSrc = Get-ChildItem -Path $tmpDir -Filter "multica.exe" -Recurse | Select-Object -First 1 -ExpandProperty FullName
    }
    if (-not $exeSrc -or -not (Test-Path $exeSrc)) {
        Remove-Item $tmpDir -Recurse -Force
        Write-Fail "multica.exe not found in downloaded archive."
    }

    Copy-Item $exeSrc (Join-Path $binDir "multica.exe") -Force
    Remove-Item $tmpDir -Recurse -Force

    Add-ToUserPath $binDir
    Write-Ok "Multica CLI installed to $binDir\multica.exe"
}

function Add-ToUserPath {
    param([string]$Dir)
    $currentPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if ($currentPath -and $currentPath.Split(";") -contains $Dir) {
        return
    }
    $newPath = if ($currentPath) { "$currentPath;$Dir" } else { $Dir }
    [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
    # Also update current session
    if ($env:Path -notlike "*$Dir*") {
        $env:Path = "$Dir;$env:Path"
    }
    Write-Info "Added $Dir to user PATH (restart your terminal for other sessions to pick it up)."
}

function Install-Cli {
    if (Test-CommandExists "multica") {
        $currentVer = Get-InstalledCliVersion
        $latestVer = Get-LatestVersion

        $currentCmp = if ($currentVer) { $currentVer -replace '^v','' } else { $null }
        $latestCmp = if ($latestVer) { $latestVer -replace '^v','' } else { $null }

        $isUpToDate = $currentCmp -and -not $latestCmp
        if (-not $isUpToDate) {
            try {
                $isUpToDate = $currentCmp -and $latestCmp -and ([System.Version]$currentCmp -ge [System.Version]$latestCmp)
            } catch {
                $isUpToDate = $currentCmp -and $latestCmp -and ($currentCmp -eq $latestCmp)
            }
        }

        if ($isUpToDate) {
            Write-Ok "Multica CLI is up to date ($currentVer)"
            return
        }

        Write-Info "Multica CLI $currentVer installed, latest is $latestVer - upgrading..."
        Install-CliBinary

        $newVer = Get-InstalledCliVersion
        Write-Ok "Multica CLI upgraded ($currentVer -> $newVer)"
        return
    }

    Install-CliBinary

    if (-not (Test-CommandExists "multica")) {
        Write-Fail "CLI installed but 'multica' not found on PATH. Restart your terminal and try again."
    }
}

# ---------------------------------------------------------------------------
# Docker check
# ---------------------------------------------------------------------------
function Test-Docker {
    if (-not (Test-CommandExists "docker")) {
        Write-Fail @"
Docker is not installed. Multica self-hosting requires Docker and Docker Compose.

Install Docker Desktop for Windows:
  https://docs.docker.com/desktop/install/windows-install/

After installing Docker, re-run this script with `$env:MULTICA_MODE="local"`.
"@
    }

    try {
        docker info 2>$null | Out-Null
    } catch {
        Write-Fail "Docker is installed but not running. Please start Docker Desktop and re-run this script."
    }

    Write-Ok "Docker is available"
}

# ---------------------------------------------------------------------------
# Server setup (self-host / local)
# ---------------------------------------------------------------------------
function Install-Server {
    Write-Info "Setting up Multica server..."
    $serverRef = Get-SelfHostRef
    Write-Info "Using self-host assets from $serverRef..."

    if (Test-Path (Join-Path $InstallDir ".git")) {
        Write-Info "Updating existing installation at $InstallDir..."
        Write-Warn "Any local changes in $InstallDir will be overwritten."
    } else {
        Write-Info "Cloning Multica repository..."
        if (-not (Test-CommandExists "git")) {
            Write-Fail "Git is not installed. Please install git and re-run."
        }
        if (Test-Path $InstallDir) {
            Write-Warn "Removing incomplete installation at $InstallDir..."
            Remove-Item $InstallDir -Recurse -Force
        }
        $parentDir = Split-Path $InstallDir -Parent
        if (-not (Test-Path $parentDir)) {
            New-Item -ItemType Directory -Path $parentDir -Force | Out-Null
        }
        git clone --depth 1 $RepoUrl $InstallDir
    }

    Push-Location $InstallDir
    Checkout-ServerRef $serverRef
    Write-Ok "Repository ready at $InstallDir ($serverRef)"

    if (-not (Test-Path ".env")) {
        Write-Info "Creating .env with random secrets..."
        Copy-Item ".env.example" ".env"
        $jwt = New-RandomHex 32
        $pgpass = New-RandomHex 24
        $content = Get-Content ".env"
        $content = $content -replace '^JWT_SECRET=.*', "JWT_SECRET=$jwt"
        $content = $content -replace '^POSTGRES_PASSWORD=.*', "POSTGRES_PASSWORD=$pgpass"
        $content = $content -replace '^(DATABASE_URL=postgres://[^:]+:)[^@]*(@.*)', "`${1}$pgpass`${2}"
        $content | Set-Content ".env"
        Write-Ok "Generated .env with random JWT_SECRET and POSTGRES_PASSWORD"
        Set-SelfHostProjectForNewEnv
    } else {
        Write-Ok "Using existing .env"
    }

    Assert-ComposeSupportsSelfHost
    # Before the port preflight, which would take another directory's running
    # stack for this one, and before pulling images for a start that is refused.
    Assert-SelfHostProjectOwned -Action "start"
    Assert-SelfHostPortsAvailable

    Write-Info "Pulling official Multica images..."
    Pull-OfficialSelfHostImages
    Write-Info "Starting Multica services (this may take a few minutes on first run)..."
    docker compose -f docker-compose.selfhost.yml up -d

    # Read the ports Compose actually published, once, and reuse them for both
    # the health check and the summary so the two can never disagree.
    $script:SelfHostBackendPort = Get-ComposePublishedPort -Service "backend" -ContainerPort 8080
    if (-not $script:SelfHostBackendPort) {
        Write-Fail "Started the stack but could not read the backend host port from Docker Compose.`n  Check it with: cd $InstallDir; docker compose -f docker-compose.selfhost.yml ps"
    }
    $script:SelfHostFrontendPort = Get-ComposePublishedPort -Service "frontend" -ContainerPort 3000
    if (-not $script:SelfHostFrontendPort) {
        Write-Fail "Started the stack but could not read the frontend host port from Docker Compose.`n  Check it with: cd $InstallDir; docker compose -f docker-compose.selfhost.yml ps"
    }

    Write-Info "Waiting for backend to be ready..."
    $script:SelfHostBackendReady = $false
    for ($i = 1; $i -le 45; $i++) {
        try {
            $null = Invoke-WebRequest -Uri "http://localhost:$($script:SelfHostBackendPort)/health" -UseBasicParsing -TimeoutSec 2
            $script:SelfHostBackendReady = $true
            break
        } catch {
            Start-Sleep -Seconds 2
        }
    }

    if ($script:SelfHostBackendReady) {
        Write-Ok "Multica server is running"
    } else {
        Write-Warn "Backend readiness was not confirmed. Check logs with:"
        Write-Host "  cd $InstallDir; docker compose -f docker-compose.selfhost.yml logs"
    }

    Pop-Location
}


# ---------------------------------------------------------------------------
# Main: Default mode (cloud)
# ---------------------------------------------------------------------------
function Start-DefaultInstall {
    Write-Host ""
    Write-Host "  Multica - Installer" -ForegroundColor White
    Write-Host ""

    Install-Cli

    Write-Host ""
    Write-Host "  ============================================" -ForegroundColor Green
    Write-Host "  [OK] Multica CLI is ready!" -ForegroundColor Green
    Write-Host "  ============================================" -ForegroundColor Green
    Write-Host ""
    Write-Host "  Next: configure your environment"
    Write-Host ""
    Write-Host "     multica setup               " -NoNewline; Write-Host "# Connect to Multica Cloud (multica.ai)" -ForegroundColor DarkGray
    Write-Host "     multica setup self-host      " -NoNewline; Write-Host "# Connect to a self-hosted server" -ForegroundColor DarkGray
    Write-Host ""
    Write-Host "  Self-hosting? Install the server first:"
    Write-Host '     $env:MULTICA_MODE="with-server"; irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex'
    Write-Host ""
}

# ---------------------------------------------------------------------------
# Main: Local mode (self-host)
# ---------------------------------------------------------------------------
function Start-LocalInstall {
    Write-Host ""
    Write-Host "  Multica - Self-Host Installer" -ForegroundColor White
    Write-Host "  Provisioning server infrastructure + installing CLI"
    Write-Host ""

    Test-Docker
    Install-Server
    Install-Cli

    Write-Host ""
    if ($script:SelfHostBackendReady) {
        Write-Host "  ============================================" -ForegroundColor Green
        Write-Host "  [OK] Multica server is running and CLI is ready!" -ForegroundColor Green
        Write-Host "  ============================================" -ForegroundColor Green
    } else {
        Write-Host "  ============================================" -ForegroundColor Yellow
        Write-Host "  [!] Multica CLI is ready, but the backend did not pass its health check." -ForegroundColor Yellow
        Write-Host "      Check the logs before connecting:" -ForegroundColor Yellow
        Write-Host "      cd $InstallDir; docker compose -f docker-compose.selfhost.yml logs" -ForegroundColor Yellow
        Write-Host "  ============================================" -ForegroundColor Yellow
    }
    Write-Host ""
    Write-Host "  Frontend:  http://localhost:$($script:SelfHostFrontendPort)"
    Write-Host "  Backend:   http://localhost:$($script:SelfHostBackendPort)"
    Write-Host "  Server at: $InstallDir"
    Write-Host ""
    Write-Host "  Next: configure your CLI to connect"
    Write-Host ""
    Write-Host "     multica setup self-host  " -NoNewline; Write-Host "# Configure + authenticate + start daemon" -ForegroundColor DarkGray
    Write-Host ""
    Write-Host "  Login: configure RESEND_API_KEY in .env for email codes,"
    Write-Host "  or read the generated code from backend logs when Resend is unset."
    Write-Host ""
    Write-Host "  To stop all services:"
    Write-Host '     $env:MULTICA_MODE="stop"; irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex'
    Write-Host ""
}

# ---------------------------------------------------------------------------
# Stop: shut down a self-hosted installation
# ---------------------------------------------------------------------------
function Start-Stop {
    Write-Host ""
    Write-Info "Stopping Multica services..."

    if (Test-Path $InstallDir) {
        Push-Location $InstallDir
        if (Test-Path "docker-compose.selfhost.yml") {
            Assert-SelfHostProjectOwned -Action "stop"
            docker compose -f docker-compose.selfhost.yml down
            Write-Ok "Docker services stopped"
        } else {
            Write-Warn "No docker-compose.selfhost.yml found at $InstallDir"
        }
        Pop-Location
    } else {
        Write-Warn "No Multica installation found at $InstallDir"
    }

    if (Test-CommandExists "multica") {
        try {
            multica daemon stop 2>$null
            Write-Ok "Daemon stopped"
        } catch {}
    }

    Write-Host ""
}

# ---------------------------------------------------------------------------
# Entry point
# ---------------------------------------------------------------------------
$mode = if ($env:MULTICA_MODE) { $env:MULTICA_MODE.ToLower() } else { "default" }

switch ($mode) {
    "with-server" { Start-LocalInstall }
    "local"       { Start-LocalInstall }  # backwards compat alias
    "stop"        { Start-Stop }
    default       { Start-DefaultInstall }
}
