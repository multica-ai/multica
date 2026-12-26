#!/usr/bin/env pwsh
# Port-contract tests for scripts/install.ps1 — the PowerShell counterpart of the
# `--with-server` cases in scripts/install.test.sh.
# Section 7 covers the CLI install itself (checksum, temp directory, binary swap).
#
# The installer used to derive the backend/frontend host port from .env with its
# own copy of the alias chain. Docker Compose gives the calling process
# environment precedence over .env, so any ambient PORT / BACKEND_PORT /
# API_PORT / SERVER_PORT / FRONTEND_PORT moved the published port while the
# installer kept probing and printing the file value (#6145).
#
# Here the docker stub plays Compose: it answers `port` from the same resolution
# Compose performs — environment first, then .env. The installer must take that
# answer as given for both the health check and the summary, which a .env-only
# derivation cannot do because the two disagree in every ambient case below.
# That real Compose resolves this way is proven against real `docker compose
# config` in scripts/selfhost-config.test.sh.

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path (Split-Path $PSCommandPath -Parent) -Parent
$InstallerPath = Join-Path $RepoRoot "scripts/install.ps1"
$PowerShellPath = (Get-Process -Id $PID).Path

# install.ps1 resolves its default install directory from USERPROFILE at load
# time. Provide one so these tests also run on a non-Windows agent.
if (-not $env:USERPROFILE) { $env:USERPROFILE = [System.IO.Path]::GetTempPath() }

function Fail-Test {
    param([string]$Message)
    Write-Host "FAIL: $Message" -ForegroundColor Red
    exit 1
}

# install.ps1 dispatches at the bottom on import, so load only the definitions.
function Get-InstallerDefinitions {
    $source = Get-Content -Raw -Path $InstallerPath
    $marker = "# Entry point"
    $index = $source.IndexOf($marker)
    if ($index -lt 0) {
        Fail-Test "could not find the entry-point marker in install.ps1"
    }
    # Trim back to the comment banner that precedes the marker.
    $banner = $source.LastIndexOf("# ---", $index)
    if ($banner -ge 0) { $index = $banner }
    return $source.Substring(0, $index)
}

# ---------------------------------------------------------------------------
# 1. install.ps1 must parse, and must no longer derive ports from .env
# ---------------------------------------------------------------------------
$parseErrors = $null
# Parse the file directly: Windows PowerShell 5.1 reads BOM-less files as ANSI,
# unlike PowerShell 7. Decoding as UTF-8 first would hide regressions like #8660.
[System.Management.Automation.Language.Parser]::ParseFile($InstallerPath, [ref]$null, [ref]$parseErrors) | Out-Null
if ($parseErrors) {
    $parseErrors | ForEach-Object { Write-Host "  $($_.Message) (line $($_.Extent.StartLineNumber))" }
    Fail-Test "install.ps1 has parse errors"
}

$installerSource = Get-Content -Raw -Path $InstallerPath
foreach ($banned in @("Get-SelfHostBackendPort", "Get-SelfHostFrontendPort", "Get-EnvFileValue")) {
    if ($installerSource -match [regex]::Escape($banned)) {
        Fail-Test "install.ps1 must not re-derive host ports from .env (found $banned)"
    }
}
foreach ($required in @(
        'Get-ComposePublishedPort -Service "backend" -ContainerPort 8080',
        'Get-ComposePublishedPort -Service "frontend" -ContainerPort 3000',
        'http://localhost:$($script:SelfHostBackendPort)/health')) {
    if ($installerSource -notmatch [regex]::Escape($required)) {
        Fail-Test "install.ps1 is missing the Compose-published-port wiring: $required"
    }
}

# ---------------------------------------------------------------------------
# 2. Get-ComposePublishedPort parses what `docker compose port` returns
# ---------------------------------------------------------------------------
$definitions = Get-InstallerDefinitions

$portReaderCases = @(
    @{ Label = "loopback binding"; Output = @("127.0.0.1:9500"); Expected = "9500" }
    @{ Label = "wildcard binding"; Output = @("0.0.0.0:9600"); Expected = "9600" }
    @{ Label = "trailing blank line"; Output = @("127.0.0.1:9700", ""); Expected = "9700" }
    @{ Label = "no output"; Output = @(); Expected = $null }
    @{ Label = "non-numeric"; Output = @("127.0.0.1:notaport"); Expected = $null }
)

foreach ($case in $portReaderCases) {
    $script:stubOutput = $case.Output
    $result = & {
        Invoke-Expression $definitions
        function docker {
            $global:LASTEXITCODE = 0
            return $script:stubOutput
        }
        Get-ComposePublishedPort -Service "backend" -ContainerPort 8080
    }
    if ($result -ne $case.Expected) {
        Fail-Test "Get-ComposePublishedPort [$($case.Label)]: expected '$($case.Expected)' got '$result'"
    }
}

# A failing `docker compose port` must produce no port, not a guess.
$failureResult = & {
    Invoke-Expression $definitions
    function docker {
        $global:LASTEXITCODE = 1
        return @()
    }
    Get-ComposePublishedPort -Service "backend" -ContainerPort 8080
}
if ($null -ne $failureResult) {
    Fail-Test "Get-ComposePublishedPort must return null when docker compose port fails, got '$failureResult'"
}

# ---------------------------------------------------------------------------
# 3. End to end: the probed URL and the printed URLs are the published ports
# ---------------------------------------------------------------------------
$cases = @(
    @{ Label = "defaults"; Env = @{}; Mutation = $null; Backend = "8080"; Frontend = "3000" }
    @{ Label = "env-file PORT"; Env = @{}; Mutation = @{ PORT = "9100" }; Backend = "9100"; Frontend = "3000" }
    @{ Label = "env-file BACKEND_PORT"; Env = @{}; Mutation = @{ BACKEND_PORT = "9200" }; Backend = "9200"; Frontend = "3000" }
    @{ Label = "env-file API_PORT"; Env = @{}; Mutation = @{ API_PORT = "9300" }; Backend = "9300"; Frontend = "3000" }
    @{ Label = "env-file SERVER_PORT"; Env = @{}; Mutation = @{ SERVER_PORT = "9400" }; Backend = "9400"; Frontend = "3000" }
    @{ Label = "env-file FRONTEND_PORT"; Env = @{}; Mutation = @{ FRONTEND_PORT = "3100" }; Backend = "8080"; Frontend = "3100" }
    @{ Label = "ambient PORT beats .env"; Env = @{ PORT = "9500" }; Mutation = @{ PORT = "9100" }; Backend = "9500"; Frontend = "3000" }
    @{ Label = "ambient BACKEND_PORT beats .env"; Env = @{ BACKEND_PORT = "9600" }; Mutation = @{ PORT = "9100" }; Backend = "9600"; Frontend = "3000" }
    @{ Label = "ambient API_PORT beats .env"; Env = @{ API_PORT = "9700" }; Mutation = @{ PORT = "9100" }; Backend = "9700"; Frontend = "3000" }
    @{ Label = "ambient SERVER_PORT beats .env"; Env = @{ SERVER_PORT = "9800" }; Mutation = @{ PORT = "9100" }; Backend = "9800"; Frontend = "3000" }
    @{ Label = "ambient FRONTEND_PORT beats .env"; Env = @{ FRONTEND_PORT = "3200" }; Mutation = @{ FRONTEND_PORT = "3100" }; Backend = "8080"; Frontend = "3200" }
    # An explicitly empty higher-priority alias contributes no port, so the chain
    # continues. Expressed through .env because whether an *ambient* empty value
    # survives into a child process is platform-dependent; the Bash suite covers
    # the ambient-empty case on POSIX.
    @{ Label = "env-file empty BACKEND_PORT falls back"; Env = @{}; Mutation = @{ BACKEND_PORT = ""; PORT = "9100" }; Backend = "9100"; Frontend = "3000" }
)

$runnerScript = Join-Path ([System.IO.Path]::GetTempPath()) "multica-install-ps1-case.ps1"

# Each case runs in its own process using the current PowerShell host, so the
# Windows PowerShell 5.1 suite cannot silently delegate its cases to PowerShell 7.
# install.ps1 uses `exit` on failure, and
# a child process is also the only way to control the ambient environment
# cleanly rather than inheriting a CI runner's PORT.
@'
param(
    [string]$InstallerPath,
    [string]$WorkDir,
    [string]$ProbeLog
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if (-not $env:USERPROFILE) { $env:USERPROFILE = [System.IO.Path]::GetTempPath() }
$env:MULTICA_INSTALL_DIR = $WorkDir
$env:MULTICA_SELFHOST_REF = "main"

$source = Get-Content -Raw -Path $InstallerPath
$index = $source.IndexOf("# Entry point")
$banner = $source.LastIndexOf("# ---", $index)
if ($banner -ge 0) { $index = $banner }
Invoke-Expression $source.Substring(0, $index)

function Get-EnvFilePortValue {
    param([string]$Key)
    $line = Get-Content (Join-Path $WorkDir ".env") |
        Where-Object { $_ -match "^$Key=" } |
        Select-Object -Last 1
    if (-not $line) { return $null }
    return $line.Substring($Key.Length + 1)
}

# Compose resolution: the process environment wins over .env.
function Resolve-ComposeValue {
    param([string]$Key)
    $fromEnv = [System.Environment]::GetEnvironmentVariable($Key)
    if ($null -ne $fromEnv) { return $fromEnv }
    return Get-EnvFilePortValue -Key $Key
}

function Get-StubBackendPort {
    foreach ($key in @("BACKEND_PORT", "API_PORT", "SERVER_PORT", "PORT")) {
        $value = Resolve-ComposeValue -Key $key
        if (-not [string]::IsNullOrEmpty($value)) { return $value }
    }
    return "8080"
}

function Get-StubFrontendPort {
    $value = Resolve-ComposeValue -Key "FRONTEND_PORT"
    if (-not [string]::IsNullOrEmpty($value)) { return $value }
    return "3000"
}

# Stand in for the external commands the installer shells out to.
$script:StubStackUp = $false
function docker {
    $global:LASTEXITCODE = 0
    $args_ = @($args)
    if ($args_.Count -ge 1 -and $args_[0] -eq "info") { return }
    if ($args_.Count -ge 1 -and $args_[0] -eq "compose") {
        if ($env:MULTICA_TEST_NO_COMPOSE) {
            $global:LASTEXITCODE = 1
            return
        }
        if ($args_ -contains "up") {
            $script:StubStackUp = $true
            return
        }
        if ($args_ -contains "config" -and $args_ -contains "--quiet") {
            # The installer's validation step. An old Compose rejects the
            # file's top-level `name:` here (#1401).
            if ($env:MULTICA_TEST_COMPOSE_REJECTS_NAME) {
                $global:LASTEXITCODE = 1
                return "(root) Additional property name is not allowed"
            }
            return
        }
        if ($args_ -contains "config") {
            # Opt-in, so the port matrix never probes real host ports.
            if (-not $env:MULTICA_TEST_COMPOSE_CONFIG) {
                $global:LASTEXITCODE = 1
                return
            }
            $config = @{
                services = @{
                    backend  = @{ ports = @(@{ mode = "ingress"; host_ip = "127.0.0.1"; target = 8080; published = "$(Get-StubBackendPort)"; protocol = "tcp" }) }
                    frontend = @{ ports = @(@{ mode = "ingress"; host_ip = "127.0.0.1"; target = 3000; published = "$(Get-StubFrontendPort)"; protocol = "tcp" }) }
                }
            }
            return (($config | ConvertTo-Json -Depth 6) -split "`n")
        }
        if ($args_ -contains "port") {
            # Nothing is published until `up`, unless the case models this
            # installation's own stack already running (an upgrade re-run).
            if (-not $script:StubStackUp -and -not $env:MULTICA_TEST_STACK_RUNNING) {
                $global:LASTEXITCODE = 1
                return
            }
            if ($args_ -contains "backend") { return "127.0.0.1:$(Get-StubBackendPort)" }
            if ($args_ -contains "frontend") { return "127.0.0.1:$(Get-StubFrontendPort)" }
            $global:LASTEXITCODE = 1
            return
        }
        if ($args_ -contains "version") {
            if ($env:MULTICA_TEST_COMPOSE_REJECTS_NAME) { return "Docker Compose version v2.2.3" }
            return "2.30.0"
        }
    }
    return
}

function git { $global:LASTEXITCODE = 0 }

# Record every probed URL instead of making a request.
function Invoke-WebRequest {
    param(
        [Parameter(Position = 0)][string]$Uri,
        [switch]$UseBasicParsing,
        [int]$TimeoutSec
    )
    Add-Content -Path $ProbeLog -Value $Uri
    if ($env:MULTICA_TEST_HEALTH_UNAVAILABLE -and $Uri -like "*/health") {
        throw "connection refused"
    }
    return [pscustomobject]@{ StatusCode = 200 }
}

# The health-check retry loop must not actually wait in tests.
function Start-Sleep { }

# The CLI install itself is out of scope for the port contract.
function Install-Cli { }
function Test-Docker { }

Start-LocalInstall
'@ | Set-Content -Path $runnerScript -Encoding UTF8

# Runs install.ps1 for one case in a child process and returns its exit code,
# rendered output and probe log. Ambient environment comes from $case.Env only.
function Invoke-InstallerCase {
    param([hashtable]$Case)

    $workDir = Join-Path ([System.IO.Path]::GetTempPath()) ("multica-ps1-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path (Join-Path $workDir ".git") -Force | Out-Null

    $envLines = @(
        "PORT=8080"
        "# BACKEND_PORT=8080"
        "# API_PORT=8080"
        "# SERVER_PORT=8080"
        "FRONTEND_PORT=3000"
        "JWT_SECRET=change-me-in-production"
        "POSTGRES_PASSWORD=multica"
    )
    if ($Case.Mutation) {
        foreach ($key in $Case.Mutation.Keys) {
            $value = $Case.Mutation[$key]
            $envLines = $envLines | ForEach-Object {
                if ($_ -match "^#?\s*$key=") { "$key=$value" } else { $_ }
            }
        }
    }
    $envLines | Set-Content -Path (Join-Path $workDir ".env") -Encoding UTF8
    Copy-Item (Join-Path $workDir ".env") (Join-Path $workDir ".env.example")
    New-Item -ItemType File -Path (Join-Path $workDir "docker-compose.selfhost.yml") -Force | Out-Null

    $probeLog = Join-Path $workDir "probes.log"
    New-Item -ItemType File -Path $probeLog -Force | Out-Null

    # Control the ambient environment explicitly so a CI runner's own PORT
    # cannot leak into the matrix. Absent must mean absent: an empty string is a
    # different input, and the chain treats it as "set but no value".
    $caseVars = @("PORT", "BACKEND_PORT", "API_PORT", "SERVER_PORT", "FRONTEND_PORT", "MULTICA_TEST_COMPOSE_CONFIG", "MULTICA_TEST_STACK_RUNNING", "MULTICA_TEST_COMPOSE_REJECTS_NAME", "MULTICA_TEST_NO_COMPOSE", "MULTICA_TEST_HEALTH_UNAVAILABLE")
    $previous = @{}
    foreach ($key in $caseVars) {
        $previous[$key] = [System.Environment]::GetEnvironmentVariable($key)
        if ($Case.Env.ContainsKey($key)) {
            Set-Item -Path "Env:$key" -Value $Case.Env[$key]
        } else {
            Remove-Item -Path "Env:$key" -ErrorAction SilentlyContinue
        }
    }

    try {
        $output = & $PowerShellPath -NoProfile -File $runnerScript -InstallerPath $InstallerPath -WorkDir $workDir -ProbeLog $probeLog 2>&1
        $exitCode = $LASTEXITCODE
    } finally {
        foreach ($key in $caseVars) {
            if ($null -eq $previous[$key]) {
                Remove-Item -Path "Env:$key" -ErrorAction SilentlyContinue
            } else {
                Set-Item -Path "Env:$key" -Value $previous[$key]
            }
        }
    }

    $probes = @(Get-Content $probeLog)
    Remove-Item $workDir -Recurse -Force -ErrorAction SilentlyContinue
    return @{ ExitCode = $exitCode; Output = ($output | Out-String); Probes = $probes }
}

function Assert-PublishedPorts {
    param([hashtable]$Case, [hashtable]$Result)

    $rendered = $Result.Output
    if ($Result.ExitCode -ne 0) {
        Write-Host $rendered
        Fail-Test "[$($Case.Label)] install.ps1 exited $($Result.ExitCode)"
    }

    $probed = ($Result.Probes | Select-Object -First 1)
    $probedPort = if ($probed -match "localhost:(\d+)/health") { $Matches[1] } else { $null }
    $printedBackend = if ($rendered -match "Backend:\s+http://localhost:(\d+)") { $Matches[1] } else { $null }
    $printedFrontend = if ($rendered -match "Frontend:\s+http://localhost:(\d+)") { $Matches[1] } else { $null }

    if ($probedPort -ne $Case.Backend -or $printedBackend -ne $Case.Backend -or $printedFrontend -ne $Case.Frontend) {
        Write-Host $rendered
        Write-Host "  compose published:   backend=$($Case.Backend) frontend=$($Case.Frontend)"
        Write-Host "  health check probed: $probedPort"
        Write-Host "  printed:             backend=$printedBackend frontend=$printedFrontend"
        Fail-Test "[$($Case.Label)] installer ports disagree with the port Compose published"
    }
}

foreach ($case in $cases) {
    Assert-PublishedPorts -Case $case -Result (Invoke-InstallerCase -Case $case)
}

# ---------------------------------------------------------------------------
# 4. A host port that is already taken stops the installer before anything is
#    pulled or started, with a fix the user can act on (#883). The port comes
#    from Compose's own resolution, so an ambient override is what gets checked.
# ---------------------------------------------------------------------------
$listener = New-Object System.Net.Sockets.TcpListener ([System.Net.IPAddress]::Loopback, 0)
$listener.Start()
try {
    $held = "$($listener.LocalEndpoint.Port)"

    $occupiedCases = @(
        @{ Label = "env-file PORT"; Env = @{ MULTICA_TEST_COMPOSE_CONFIG = "1" }; Mutation = @{ PORT = $held }; Setting = "PORT=<free port>" }
        @{ Label = "ambient PORT beats .env"; Env = @{ MULTICA_TEST_COMPOSE_CONFIG = "1"; PORT = $held }; Mutation = $null; Setting = "PORT=<free port>" }
        @{ Label = "env-file BACKEND_PORT"; Env = @{ MULTICA_TEST_COMPOSE_CONFIG = "1" }; Mutation = @{ BACKEND_PORT = $held }; Setting = "PORT=<free port>" }
        @{ Label = "env-file FRONTEND_PORT"; Env = @{ MULTICA_TEST_COMPOSE_CONFIG = "1" }; Mutation = @{ FRONTEND_PORT = $held }; Setting = "FRONTEND_PORT=<free port>" }
    )
    foreach ($case in $occupiedCases) {
        $result = Invoke-InstallerCase -Case $case
        if ($result.ExitCode -eq 0) {
            Write-Host $result.Output
            Fail-Test "[$($case.Label)] installer must not continue when port $held is already in use"
        }
        if ($result.Output -notmatch [regex]::Escape("Port $held is already in use") -or
            $result.Output -notmatch [regex]::Escape($case.Setting)) {
            Write-Host $result.Output
            Fail-Test "[$($case.Label)] expected an actionable occupied-port error naming $held and $($case.Setting)"
        }
        if ($result.Probes.Count -gt 0 -or $result.Output -match "Starting Multica services") {
            Write-Host $result.Output
            Fail-Test "[$($case.Label)] installer started the stack despite the occupied port"
        }
    }

    # Re-running over this installation's own running stack: the port is busy
    # only because Compose already publishes it for us, which is not a conflict.
    $ownStack = @{ Label = "own running stack"; Env = @{ MULTICA_TEST_COMPOSE_CONFIG = "1"; MULTICA_TEST_STACK_RUNNING = "1" }; Mutation = @{ PORT = $held }; Backend = $held; Frontend = "3000" }
    Assert-PublishedPorts -Case $ownStack -Result (Invoke-InstallerCase -Case $ownStack)
} finally {
    $listener.Stop()
}

# A free port goes straight through the preflight.
$probe = New-Object System.Net.Sockets.TcpListener ([System.Net.IPAddress]::Loopback, 0)
$probe.Start()
$free = "$($probe.LocalEndpoint.Port)"
$probe.Stop()
$freeCase = @{ Label = "free port"; Env = @{ MULTICA_TEST_COMPOSE_CONFIG = "1" }; Mutation = @{ PORT = $free }; Backend = $free; Frontend = "3000" }
Assert-PublishedPorts -Case $freeCase -Result (Invoke-InstallerCase -Case $freeCase)

# ---------------------------------------------------------------------------
# 5. A Compose release too old for the file's top-level `name:` (or no Compose
#    v2 plugin at all) stops the installer before anything is pulled or
#    started, with an error that says what to upgrade (#1401).
# ---------------------------------------------------------------------------
$composeCases = @(
    @{ Label = "old compose"; Env = @{ MULTICA_TEST_COMPOSE_REJECTS_NAME = "1" }; Mutation = $null; Expect = @("Your Docker Compose is too old", "Found: Docker Compose version v2.2.3", "Additional property name is not allowed") }
    @{ Label = "no compose v2"; Env = @{ MULTICA_TEST_NO_COMPOSE = "1" }; Mutation = $null; Expect = @("Docker Compose v2 is required") }
)
foreach ($case in $composeCases) {
    $result = Invoke-InstallerCase -Case $case
    if ($result.ExitCode -eq 0) {
        Write-Host $result.Output
        Fail-Test "[$($case.Label)] installer must not continue with an unusable Docker Compose"
    }
    foreach ($text in $case.Expect) {
        if ($result.Output -notmatch [regex]::Escape($text)) {
            Write-Host $result.Output
            Fail-Test "[$($case.Label)] expected the error to contain: $text"
        }
    }
    if ($result.Probes.Count -gt 0 -or $result.Output -match "Pulling official Multica images") {
        Write-Host $result.Output
        Fail-Test "[$($case.Label)] installer pulled or started the stack despite an unusable Docker Compose"
    }
}

# ---------------------------------------------------------------------------
# 6. The summary reports backend readiness from the health check: a backend
#    that never answered must not be announced as running, while slow starts
#    stay non-fatal and keep the log command and URLs.
# ---------------------------------------------------------------------------
$readyCase = @{ Label = "backend ready"; Env = @{}; Mutation = $null; Backend = "8080"; Frontend = "3000" }
$readyResult = Invoke-InstallerCase -Case $readyCase
Assert-PublishedPorts -Case $readyCase -Result $readyResult
foreach ($text in @("[OK] Multica server is running", "[OK] Multica server is running and CLI is ready!")) {
    if ($readyResult.Output -notmatch [regex]::Escape($text)) {
        Write-Host $readyResult.Output
        Fail-Test "[$($readyCase.Label)] expected the output to contain: $text"
    }
}
if ($readyResult.Output -match "did not pass its health check" -or $readyResult.Output -match "readiness was not confirmed") {
    Write-Host $readyResult.Output
    Fail-Test "[$($readyCase.Label)] installer reported an unready backend after the health check passed"
}

$unreadyCase = @{ Label = "health timeout"; Env = @{ MULTICA_TEST_HEALTH_UNAVAILABLE = "1" }; Mutation = $null; Backend = "8080"; Frontend = "3000" }
$unreadyResult = Invoke-InstallerCase -Case $unreadyCase
Assert-PublishedPorts -Case $unreadyCase -Result $unreadyResult
if ($unreadyResult.Output -match "Multica server is running") {
    Write-Host $unreadyResult.Output
    Fail-Test "[$($unreadyCase.Label)] installer claimed the backend was running after all health probes failed"
}
foreach ($text in @(
        "Backend readiness was not confirmed",
        "[!] Multica CLI is ready, but the backend did not pass its health check.",
        "Check the logs before connecting:",
        "docker compose -f docker-compose.selfhost.yml logs")) {
    if ($unreadyResult.Output -notmatch [regex]::Escape($text)) {
        Write-Host $unreadyResult.Output
        Fail-Test "[$($unreadyCase.Label)] expected the output to contain: $text"
    }
}
if ($unreadyResult.Probes.Count -ne 45) {
    Fail-Test "[$($unreadyCase.Label)] expected 45 health probes, got $($unreadyResult.Probes.Count)"
}

# ---------------------------------------------------------------------------
# 7. CLI install from the default entry point: the archive is installed only
#    when it matches its checksums.txt entry, every run downloads into its own
#    temp directory, and a failed swap keeps the installed multica.exe. The
#    installed version is compared in full, so a source build is not mistaken
#    for the release it is based on.
# ---------------------------------------------------------------------------
$cliRunnerScript = Join-Path ([System.IO.Path]::GetTempPath()) "multica-install-ps1-cli-case.ps1"
@'
param(
    [string]$InstallerPath,
    [string]$FixtureDir,
    [string]$RequestLog
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$source = Get-Content -Raw -Path $InstallerPath
$index = $source.IndexOf("# Entry point")
$banner = $source.LastIndexOf("# ---", $index)
if ($banner -ge 0) { $index = $banner }
Invoke-Expression $source.Substring(0, $index)

$script:Target = Join-Path (Join-Path $env:USERPROFILE ".multica\bin") "multica.exe"

function Get-WindowsCliArch { return "amd64" }

function Invoke-RestMethod {
    [CmdletBinding()]
    param([string]$Uri)
    return [pscustomobject]@{ tag_name = $env:MULTICA_TEST_LATEST }
}

# Serve the release assets from the fixture directory and record each request.
function Invoke-WebRequest {
    [CmdletBinding()]
    param([string]$Uri, [string]$OutFile, [switch]$UseBasicParsing)
    Add-Content -Path $RequestLog -Value $Uri
    if ($Uri -like "*/checksums.txt") {
        if ($env:MULTICA_TEST_CHECKSUMS -eq "unavailable") { throw "404 Not Found" }
        $body = [System.IO.File]::ReadAllBytes((Join-Path $FixtureDir "checksums-$($env:MULTICA_TEST_CHECKSUMS).txt"))
        return [pscustomobject]@{ Content = $body }
    }
    Copy-Item -LiteralPath (Join-Path $FixtureDir "multica.zip") -Destination $OutFile
}

# The installed CLI: present when the case installs over an existing binary.
if ($env:MULTICA_TEST_INSTALLED) {
    function multica {
        if ($args.Count -ge 1 -and $args[0] -eq "version") {
            return "multica $($env:MULTICA_TEST_INSTALLED) (commit: 0000000, built: 2026-01-01T00:00:00Z)"
        }
    }
} else {
    function Test-CommandExists {
        param([string]$Name)
        if ($Name -eq "multica") { return (Test-Path -LiteralPath $script:Target) }
        return $null -ne (Get-Command $Name -ErrorAction SilentlyContinue)
    }
}

# Never touch the real user PATH.
function Add-ToUserPath { }

# ReplaceFile can fail after it has already moved the original to the backup
# name; that is the case the installer must recover from.
if ($env:MULTICA_TEST_REPLACE_FAILS) {
    function Invoke-FileReplace {
        param([string]$Source, [string]$Destination, [string]$Backup)
        [System.IO.File]::Move($Destination, $Backup)
        throw "simulated ReplaceFile failure"
    }
}

Start-DefaultInstall
'@ | Set-Content -Path $cliRunnerScript -Encoding UTF8

$fixtureDir = Join-Path ([System.IO.Path]::GetTempPath()) ("multica-ps1-fixture-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path (Join-Path $fixtureDir "archive") -Force | Out-Null
Set-Content -Path (Join-Path $fixtureDir "archive/multica.exe") -Value "new-binary" -NoNewline
Compress-Archive -Path (Join-Path $fixtureDir "archive/multica.exe") -DestinationPath (Join-Path $fixtureDir "multica.zip")
$fixtureHash = (Get-FileHash -Path (Join-Path $fixtureDir "multica.zip") -Algorithm SHA256).Hash.ToLowerInvariant()
$otherHash = "0" * 64
$checksumFixtures = @{
    valid = "$otherHash  multica-cli-0.15.0-windows-arm64.zip`n$($fixtureHash.ToUpperInvariant())  multica-cli-0.15.0-windows-amd64.zip`n"
    # Only names other than the downloaded asset: a longer name that merely
    # contains it, the legacy archive name, and the asset name in another case.
    missing = "$otherHash  multica-cli-0.15.0-windows-arm64.zip`n$fixtureHash  multica-cli-0.15.0-windows-amd64.zip.sbom.json`n$fixtureHash  multica_windows_amd64.zip`n$fixtureHash  MULTICA-CLI-0.15.0-WINDOWS-AMD64.ZIP`n"
    mismatch = "$otherHash  multica-cli-0.15.0-windows-amd64.zip`n"
}
foreach ($name in $checksumFixtures.Keys) {
    [System.IO.File]::WriteAllText((Join-Path $fixtureDir "checksums-$name.txt"), $checksumFixtures[$name])
}

$script:ManualBackups = @("multica.exe.manual.old", "multica.exe.FEDCBA9876543210FEDCBA9876543210.old", "multica.exe.bak")

# Runs the default (CLI) install for one case in a child process with its own
# USERPROFILE and temp directory, and reports what ended up on disk.
function Invoke-CliInstallCase {
    param([hashtable]$Case)

    $root = Join-Path ([System.IO.Path]::GetTempPath()) ("multica-ps1-cli-" + [guid]::NewGuid().ToString("N"))
    $userProfile = Join-Path $root "home"
    $tempDir = Join-Path $root "temp"
    $binDir = Join-Path $userProfile ".multica\bin"
    $target = Join-Path $binDir "multica.exe"
    New-Item -ItemType Directory -Path $binDir -Force | Out-Null
    New-Item -ItemType Directory -Path $tempDir -Force | Out-Null
    if ($Case.Env.ContainsKey("MULTICA_TEST_INSTALLED")) {
        Set-Content -Path $target -Value "old-binary" -NoNewline
    }
    # A backup an earlier upgrade could not delete while the old CLI ran.
    Set-Content -Path (Join-Path $binDir "multica.exe.0123456789abcdef0123456789abcdef.old") -Value "stale" -NoNewline
    # Backups the user made by hand, including one whose name only looks like
    # the installer's; the installer must never remove these.
    foreach ($manual in $script:ManualBackups) {
        Set-Content -Path (Join-Path $binDir $manual) -Value "manual" -NoNewline
    }
    # Whatever already sits at the fixed path the installer used to wipe.
    $foreign = Join-Path $tempDir "multica-install"
    New-Item -ItemType Directory -Path $foreign -Force | Out-Null
    Set-Content -Path (Join-Path $foreign "keep.txt") -Value "not the installer's" -NoNewline

    $requestLog = Join-Path $root "requests.log"
    New-Item -ItemType File -Path $requestLog -Force | Out-Null

    $caseVars = @("USERPROFILE", "TMP", "TEMP", "TMPDIR", "MULTICA_TEST_LATEST", "MULTICA_TEST_CHECKSUMS", "MULTICA_TEST_INSTALLED", "MULTICA_TEST_REPLACE_FAILS")
    $values = @{ USERPROFILE = $userProfile; TMP = $tempDir; TEMP = $tempDir; TMPDIR = $tempDir; MULTICA_TEST_LATEST = "v0.15.0"; MULTICA_TEST_CHECKSUMS = "valid" }
    foreach ($key in $Case.Env.Keys) { $values[$key] = $Case.Env[$key] }
    $previous = @{}
    foreach ($key in $caseVars) {
        $previous[$key] = [System.Environment]::GetEnvironmentVariable($key)
        if ($values.ContainsKey($key)) {
            Set-Item -Path "Env:$key" -Value $values[$key]
        } else {
            Remove-Item -Path "Env:$key" -ErrorAction SilentlyContinue
        }
    }

    try {
        $output = & $PowerShellPath -NoProfile -File $cliRunnerScript -InstallerPath $InstallerPath -FixtureDir $fixtureDir -RequestLog $requestLog 2>&1
        $exitCode = $LASTEXITCODE
    } finally {
        foreach ($key in $caseVars) {
            if ($null -eq $previous[$key]) {
                Remove-Item -Path "Env:$key" -ErrorAction SilentlyContinue
            } else {
                Set-Item -Path "Env:$key" -Value $previous[$key]
            }
        }
    }

    $result = @{
        ExitCode = $exitCode
        Output = ($output | Out-String)
        Requests = @(Get-Content $requestLog)
        Binary = if (Test-Path -LiteralPath $target) { Get-Content -Raw -LiteralPath $target } else { $null }
        BinFiles = @(Get-ChildItem -LiteralPath $binDir -Force | ForEach-Object { $_.Name } | Sort-Object)
        TempEntries = @(Get-ChildItem -LiteralPath $tempDir -Force | ForEach-Object { $_.Name })
        ForeignKept = Test-Path -LiteralPath (Join-Path $foreign "keep.txt")
    }
    Remove-Item $root -Recurse -Force -ErrorAction SilentlyContinue
    return $result
}

function Assert-CliCase {
    param([hashtable]$Case, [hashtable]$Result)

    $label = $Case.Label
    $fail = {
        param([string]$Message)
        Write-Host $Result.Output
        Fail-Test "[$label] $Message"
    }

    if ($Case.Succeeds -and $Result.ExitCode -ne 0) { & $fail "installer exited $($Result.ExitCode)" }
    if (-not $Case.Succeeds -and $Result.ExitCode -eq 0) { & $fail "installer must fail" }
    if ($Result.Binary -ne $Case.Binary) { & $fail "expected multica.exe to contain '$($Case.Binary)', got '$($Result.Binary)'" }
    if ($Case.Downloads -and $Result.Requests.Count -eq 0) { & $fail "expected the release to be downloaded" }
    if (-not $Case.Downloads -and $Result.Requests.Count -gt 0) { & $fail "expected no download, got: $($Result.Requests -join ', ')" }
    foreach ($text in $Case.Expect) {
        if ($Result.Output -notmatch [regex]::Escape($text)) { & $fail "expected the output to contain: $text" }
    }
    # No staged copy or backup from this run is left behind; a completed
    # install also clears the stale backup, and only that one.
    $stale = "multica.exe.0123456789abcdef0123456789abcdef.old"
    foreach ($manual in $script:ManualBackups) {
        if ($Result.BinFiles -notcontains $manual) { & $fail "installer removed the user's backup $manual" }
    }
    $installed = $Case.Succeeds -and $Case.Downloads
    if ($installed -and $Result.BinFiles -contains $stale) { & $fail "a completed install must remove the stale backup $stale" }
    if (-not $installed -and $Result.BinFiles -notcontains $stale) { & $fail "an install that changed nothing must keep the stale backup $stale" }
    $leftovers = @($Result.BinFiles | Where-Object { $_ -ne "multica.exe" -and $_ -ne $stale -and $script:ManualBackups -notcontains $_ })
    if ($leftovers.Count -gt 0) {
        & $fail "unexpected files in the bin directory: $($leftovers -join ', ')"
    }
    if (-not $Result.ForeignKept) { & $fail "installer removed a directory it did not create" }
    if (($Result.TempEntries -join ",") -ne "multica-install") {
        & $fail "installer left temp files behind: $($Result.TempEntries -join ', ')"
    }
}

$cliCases = @(
    @{ Label = "upgrade from an older release"; Env = @{ MULTICA_TEST_INSTALLED = "0.14.0" }; Succeeds = $true; Downloads = $true; Binary = "new-binary"; Expect = @("Checksum verified", "v0.14.0 installed, latest is v0.15.0") }
    @{ Label = "fresh install"; Env = @{}; Succeeds = $true; Downloads = $true; Binary = "new-binary"; Expect = @("Checksum verified", "Multica CLI installed to") }
    @{ Label = "checksums.txt unavailable"; Env = @{ MULTICA_TEST_INSTALLED = "0.14.0"; MULTICA_TEST_CHECKSUMS = "unavailable" }; Succeeds = $false; Downloads = $true; Binary = "old-binary"; Expect = @("Could not download", "checksums.txt", "Refusing to install") }
    @{ Label = "no checksum entry"; Env = @{ MULTICA_TEST_INSTALLED = "0.14.0"; MULTICA_TEST_CHECKSUMS = "missing" }; Succeeds = $false; Downloads = $true; Binary = "old-binary"; Expect = @("no SHA256 entry for multica-cli-0.15.0-windows-amd64.zip", "Refusing to install") }
    @{ Label = "checksum mismatch"; Env = @{ MULTICA_TEST_INSTALLED = "0.14.0"; MULTICA_TEST_CHECKSUMS = "mismatch" }; Succeeds = $false; Downloads = $true; Binary = "old-binary"; Expect = @("Checksum verification failed") }
    @{ Label = "fresh install without checksum"; Env = @{ MULTICA_TEST_CHECKSUMS = "unavailable" }; Succeeds = $false; Downloads = $true; Binary = $null; Expect = @("Refusing to install") }
    @{ Label = "swap fails"; Env = @{ MULTICA_TEST_INSTALLED = "0.14.0"; MULTICA_TEST_REPLACE_FAILS = "1" }; Succeeds = $false; Downloads = $true; Binary = "old-binary"; Expect = @("simulated ReplaceFile failure", "The previously installed CLI was kept") }
    @{ Label = "source build of the latest release"; Env = @{ MULTICA_TEST_INSTALLED = "v0.15.0-3-gabc1234-dirty" }; Succeeds = $true; Downloads = $true; Binary = "new-binary"; Expect = @("v0.15.0-3-gabc1234-dirty installed, latest is v0.15.0") }
    @{ Label = "older source build installed"; Env = @{ MULTICA_TEST_INSTALLED = "v0.14.0-3-gabc1234" }; Succeeds = $true; Downloads = $true; Binary = "new-binary"; Expect = @("v0.14.0-3-gabc1234 installed, latest is v0.15.0") }
    @{ Label = "newer source build installed"; Env = @{ MULTICA_TEST_INSTALLED = "v0.17.0-3-gabc1234" }; Succeeds = $true; Downloads = $false; Binary = "old-binary"; Expect = @("Multica CLI is up to date (v0.17.0-3-gabc1234)") }
    @{ Label = "latest release installed"; Env = @{ MULTICA_TEST_INSTALLED = "0.15.0" }; Succeeds = $true; Downloads = $false; Binary = "old-binary"; Expect = @("Multica CLI is up to date (v0.15.0)") }
    @{ Label = "newer release installed"; Env = @{ MULTICA_TEST_INSTALLED = "0.16.0" }; Succeeds = $true; Downloads = $false; Binary = "old-binary"; Expect = @("Multica CLI is up to date (v0.16.0)") }
)
foreach ($case in $cliCases) {
    Assert-CliCase -Case $case -Result (Invoke-CliInstallCase -Case $case)
}

Remove-Item $fixtureDir -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item $cliRunnerScript -Force -ErrorAction SilentlyContinue

Remove-Item $runnerScript -Force -ErrorAction SilentlyContinue
Write-Host "install.ps1 tests passed" -ForegroundColor Green
# The expected-failure cases leave the last child's exit code in $LASTEXITCODE,
# which `powershell -command` would report as the script's own result.
exit 0
