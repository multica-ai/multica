# Multica local development launcher for Windows (PowerShell 5.1+).
#
# Why this exists: scripts/dev-env.sh verifies process identity with lsof/ss and
# POSIX `ps -o pgid/ppid`, which are unavailable or incompatible on Git Bash for
# Windows. This script starts the same four components using the repo's own
# Makefile targets and the local CLI, without modifying any tracked source.
#
# Usage (from the repo root, or any directory):
#   powershell -ExecutionPolicy Bypass -File scripts\dev-windows.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\dev-windows.ps1 -Stop
#   powershell -ExecutionPolicy Bypass -File scripts\dev-windows.ps1 -EnvName multica-320
#
# Optional parameters:
#   -EnvFile <path>   Env file to load (default: <repo>\.env)
#   -EnvName <name>   ~/.multica/dev/envs/<name>/manifest.env to use (auto-detected by port)
#   -Stop             Stop the daemon and the components owned by this checkout

[CmdletBinding()]
param(
    [string]$EnvFile,
    [string]$EnvName,
    [switch]$Stop
)

$ErrorActionPreference = 'Stop'
$RepoRoot = Split-Path -Parent $PSScriptRoot
if (-not $EnvFile) { $EnvFile = Join-Path $RepoRoot '.env' }
$DevEnvsRoot = Join-Path $HOME '.multica\dev\envs'

# --------------------------------------------------------------------------- helpers ---
function Read-KeyValueFile([string]$Path) {
    $result = @{}
    if (-not (Test-Path $Path)) { return $result }
    foreach ($line in Get-Content -LiteralPath $Path) {
        if ($line -match '^\s*([A-Za-z_][A-Za-z0-9_]*)=(.*)$') {
            $key = $Matches[1]
            $value = $Matches[2].Trim()
            if ($value.Length -ge 2 -and
                (($value.StartsWith('"') -and $value.EndsWith('"')) -or
                 ($value.StartsWith("'") -and $value.EndsWith("'")))) {
                $value = $value.Substring(1, $value.Length - 2)
            }
            $result[$key] = $value
        }
    }
    return $result
}

function Clear-IdentityEnv {
    # Mirrors CLEAN_ENV in scripts/dev-env.sh: production agent identity vars
    # silently override a local daemon's own config and cause bare 401s.
    foreach ($key in @(
        'MULTICA_SERVER_URL', 'MULTICA_TOKEN', 'MULTICA_WORKSPACE_ID',
        'MULTICA_DAEMON_PORT', 'MULTICA_AGENT_ID', 'MULTICA_AGENT_NAME',
        'MULTICA_TASK_ID', 'MULTICA_TASK_SLOT', 'MULTICA_TASK_CONFIG_ROOT',
        'MULTICA_TASK_WORKSPACES_ROOT', 'MULTICA_TASK_ENV_FILE'
    )) {
        [Environment]::SetEnvironmentVariable($key, $null)
    }
}

function Get-PortOwner([int]$Port) {
    $conn = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if (-not $conn) { return $null }
    $proc = Get-CimInstance Win32_Process -Filter "ProcessId=$($conn.OwningProcess)" -ErrorAction SilentlyContinue
    if (-not $proc) { return $null }
    return [pscustomobject]@{
        Pid         = [int]$proc.ProcessId
        Path        = [string]$proc.ExecutablePath
        CommandLine = [string]$proc.CommandLine
    }
}

function Test-OwnsPort([string]$Component, $Owner) {
    if (-not $Owner) { return $false }
    $repo = $RepoRoot.Replace('\', '/').ToLowerInvariant()
    $exePath = if ($Owner.Path) { $Owner.Path.Replace('\', '/').ToLowerInvariant() } else { '' }
    $cmd = if ($Owner.CommandLine) { $Owner.CommandLine.Replace('\', '/').ToLowerInvariant() } else { '' }
    switch ($Component) {
        'api' {
            return ($exePath -eq "$repo/server/bin/server") -or
                   ($exePath -eq "$repo/server/bin/server.exe")
        }
        'web' {
            return ($cmd -like "*$repo*") -and
                   (($cmd -like '*start-server.js*') -or ($cmd -like '*next dev*') -or ($cmd -like '*dev:web*'))
        }
        'collab' {
            return ($cmd -like "*$repo*") -and
                   ((($cmd -like '*tsx*') -and ($cmd -like '*src/index.ts*')) -or ($cmd -like '*dev:collab*'))
        }
    }
    return $false
}

function Stop-Tree([int]$ProcessId) {
    # taskkill /T reaches the whole Windows process tree (pnpm -> turbo -> next).
    Invoke-Native 'taskkill.exe' @('/T', '/F', '/PID', "$ProcessId") -SuppressStdErr | Out-Null
    Start-Sleep -Milliseconds 600
}

function Ensure-PortFree([string]$Component, [int]$Port) {
    $owner = Get-PortOwner $Port
    if (-not $owner) { return }
    if (-not (Test-OwnsPort $Component $owner)) {
        throw "Port $Port is used by pid $($owner.Pid) ($($owner.Path)), which is not owned by this checkout. Stop it manually before running."
    }
    Write-Host "  stopping stale $Component on :$Port (pid $($owner.Pid))"
    Stop-Tree $owner.Pid
}

function Start-Detached([string]$Component, [string]$FilePath, [string[]]$Arguments, [string]$WorkDir) {
    $out = Join-Path $script:LogDir "$Component.log"
    $err = Join-Path $script:LogDir "$Component.err.log"
    $procArgs = @{
        FilePath               = $FilePath
        WorkingDirectory       = $WorkDir
        RedirectStandardOutput = $out
        RedirectStandardError  = $err
        PassThru               = $true
    }
    if ($Arguments -and $Arguments.Count -gt 0) { $procArgs['ArgumentList'] = $Arguments }
    $proc = Start-Process @procArgs
    Write-Host "  launched $Component (pid $($proc.Id)), log: $out"
    return
}

function Wait-ForHttp([string]$Component, [string]$Url, [int]$TimeoutSec = 180) {
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    while ((Get-Date) -lt $deadline) {
        try {
            $resp = Invoke-WebRequest -Uri $Url -TimeoutSec 5 -UseBasicParsing -ErrorAction Stop
            if ($resp.StatusCode -eq 200) { return $true }
        } catch { }
        Start-Sleep -Seconds 2
    }
    throw "$Component did not become healthy at $Url within ${TimeoutSec}s. Check $(Join-Path $script:LogDir "$Component.log")."
}

function Invoke-JsonPost([string]$Url, [string]$Json, [hashtable]$Headers = @{}) {
    $params = @{ Uri = $Url; Method = 'Post'; ContentType = 'application/json'; Body = $Json; TimeoutSec = 10 }
    if ($Headers.Count -gt 0) { $params['Headers'] = $Headers }
    return Invoke-RestMethod @params
}

function Invoke-Native([string]$FilePath, [string[]]$Arguments, [switch]$SuppressStdErr) {
    # PowerShell 5.1 turns native stderr into a terminating error when
    # $ErrorActionPreference = 'Stop'; isolate native calls from that.
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        if ($SuppressStdErr) {
            return (& $FilePath @Arguments 2>$null | Out-String)
        }
        return (& $FilePath @Arguments | Out-String)
    } finally {
        $ErrorActionPreference = $previous
    }
}

function Invoke-DaemonCli([string[]]$Arguments, [switch]$Quiet) {
    # Do not use Start-Process -Wait with redirected handles for `daemon start`:
    # the spawned daemon inherits those handles and keeps them open forever.
    $cmdLine = "`"$script:MulticaExe`" $($Arguments -join ' ')"
    $output = Invoke-Native 'cmd.exe' @('/c', $cmdLine) -SuppressStdErr
    if (-not $Quiet -and $output.Trim()) { Write-Host $output.TrimEnd() }
    if (-not $Quiet -and $LASTEXITCODE -ne 0) {
        throw "multica $($Arguments -join ' ') failed (exit $LASTEXITCODE)"
    }
    return $output
}

function Read-ProfileConfig([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return $null }
    try {
        return (Get-Content -LiteralPath $Path -Raw | ConvertFrom-Json)
    } catch { return $null }
}

function Write-Utf8NoBom([string]$Path, [string]$Content) {
    [System.IO.File]::WriteAllText($Path, $Content, (New-Object System.Text.UTF8Encoding($false)))
}

# --------------------------------------------------------------------------- configuration ---
if (-not (Test-Path -LiteralPath $EnvFile)) { throw "Missing env file: $EnvFile" }
$envValues = Read-KeyValueFile $EnvFile
foreach ($key in $envValues.Keys) {
    if ($key -match '^[A-Za-z_][A-Za-z0-9_]*$') {
        [Environment]::SetEnvironmentVariable($key, [string]$envValues[$key])
    }
}
Clear-IdentityEnv

$BackendPort = if ($envValues['PORT']) { [int]$envValues['PORT'] } else { 8080 }
$FrontendPort = if ($envValues['FRONTEND_PORT']) { [int]$envValues['FRONTEND_PORT'] } else { 3000 }

# Find the dev-env manifest matching this checkout's backend port (or use -EnvName).
$manifest = $null
$manifestDir = $null
if ($EnvName) {
    $manifestDir = Join-Path $DevEnvsRoot $EnvName
    $manifest = Read-KeyValueFile (Join-Path $manifestDir 'manifest.env')
} elseif (Test-Path $DevEnvsRoot) {
    foreach ($dir in (Get-ChildItem $DevEnvsRoot -Directory | Sort-Object LastWriteTime -Descending)) {
        $candidate = Join-Path $dir.FullName 'manifest.env'
        if (-not (Test-Path $candidate)) { continue }
        $parsed = Read-KeyValueFile $candidate
        if ([int]$parsed['BACKEND_PORT'] -eq $BackendPort) {
            $manifest = $parsed
            $manifestDir = $dir.FullName
            break
        }
    }
}

$CollabPort = if ($manifest -and $manifest['COLLAB_PORT']) { [int]$manifest['COLLAB_PORT'] } else { 14000 + ($BackendPort - 18000) }
$CollabCallbackPort = $CollabPort + 1000
$Profile = if ($manifest -and $manifest['PROFILE']) { $manifest['PROFILE'] } else { "dev-$(Split-Path -Leaf $RepoRoot)-local" }
$WorkspacesRoot = if ($manifest -and $manifest['WORKSPACES_ROOT']) { $manifest['WORKSPACES_ROOT'] } else { Join-Path $HOME "multica_workspaces_$Profile" }
if ($WorkspacesRoot -match '^/([a-z])/(.*)$') {
    # Git Bash /c/Users/... -> C:\Users\...
    $WorkspacesRoot = "$($Matches[1].ToUpper()):\$($Matches[2].Replace('/', '\'))"
}
$script:LogDir = if ($manifestDir) { Join-Path $manifestDir 'logs' } else { Join-Path $HOME '.multica\dev\envs\local\logs' }
New-Item -ItemType Directory -Force -Path $script:LogDir | Out-Null

$CollabSecretFile = if ($manifestDir) { Join-Path $manifestDir 'collab.secret' } else { $null }
$CollabSecret = if ($CollabSecretFile -and (Test-Path $CollabSecretFile)) {
    (Get-Content -LiteralPath $CollabSecretFile -Raw).Trim()
} else {
    -join ((1..64) | ForEach-Object { '{0:x}' -f (Get-Random -Maximum 16) })
}
$CdnDomain = if ($envValues['S3_BUCKET']) {
    $envValues['CLOUDFRONT_DOMAIN']
} else {
    try { ([Uri]$envValues['LOCAL_UPLOAD_BASE_URL']).Host } catch { 'localhost' }
}

$env:FRONTEND_PORT = "$FrontendPort"
$env:MULTICA_APP_URL = "http://localhost:$FrontendPort"
$env:NEXT_PUBLIC_API_URL = "http://localhost:$BackendPort"
$env:NEXT_PUBLIC_WS_URL = "ws://localhost:$BackendPort/ws"
$env:MULTICA_SERVER_URL = "ws://localhost:$BackendPort/ws"
$env:MULTICA_DEV_PROFILE = $Profile
$env:MULTICA_WORKSPACES_ROOT = $WorkspacesRoot

$ProfileDir = Join-Path $HOME ".multica\profiles\$Profile"
$ConfigPath = Join-Path $ProfileDir 'config.json'
$MulticaBin = Join-Path $RepoRoot 'server\bin\multica'
$MulticaExe = "$MulticaBin.exe"
$script:MulticaExe = $MulticaExe
$ServerBin = Join-Path $RepoRoot 'server\bin\server'
$CommitShort = (git -C $RepoRoot rev-parse --short HEAD).Trim()
$CommitFull = (git -C $RepoRoot rev-parse HEAD).Trim()

$pnpmCmd = (Get-Command 'pnpm.cmd' -ErrorAction SilentlyContinue).Source
if (-not $pnpmCmd) {
    $pnpmPs1 = (Get-Command 'pnpm' -ErrorAction SilentlyContinue).Source
    if ($pnpmPs1) { $pnpmCmd = Join-Path (Split-Path $pnpmPs1) 'pnpm.cmd' }
}
if (-not $pnpmCmd -or -not (Test-Path $pnpmCmd)) { throw 'pnpm.cmd not found on PATH.' }

# --------------------------------------------------------------------------- stop ---
if ($Stop) {
    Write-Host "==> Stopping environment '$Profile'"
    if (Test-Path $MulticaExe) {
        Invoke-DaemonCli @('daemon', 'stop', '--force', '--profile', $Profile) -Quiet | Out-Null
    }
    foreach ($pair in @(@('web', $FrontendPort), @('collab', $CollabPort), @('api', $BackendPort))) {
        $owner = Get-PortOwner ([int]$pair[1])
        if ($owner -and (Test-OwnsPort $pair[0] $owner)) {
            Write-Host "  stopping $($pair[0]) (pid $($owner.Pid))"
            Stop-Tree $owner.Pid
        }
    }
    Write-Host '==> Stopped.'
    exit 0
}

# --------------------------------------------------------------------------- start ---
Write-Host "==> Environment $Profile (api :$BackendPort, web :$FrontendPort, collab :$CollabPort)"

# Backend: build with the current commit stamped into /health, then launch.
if (-not (Test-OwnsPort 'api' (Get-PortOwner $BackendPort))) {
    Ensure-PortFree 'api' $BackendPort
    Push-Location (Join-Path $RepoRoot 'server')
    try {
        $buildOut = Invoke-Native 'go' @('build', '-ldflags', "-X main.commit=$CommitShort", '-o', 'bin/server', './cmd/server')
        if ($LASTEXITCODE -ne 0) { throw "go build ./cmd/server failed: $buildOut" }
    } finally { Pop-Location }
    $env:COLLAB_INTERNAL_URL = "http://127.0.0.1:$CollabPort"
    $env:COLLAB_SECRET = $CollabSecret
    $env:COLLAB_CALLBACK_ADDR = "127.0.0.1:$CollabCallbackPort"
    $env:MULTICA_ALLOW_PROCESS_DUMP = '1'
    Start-Detached 'api' $ServerBin @() (Join-Path $RepoRoot 'server')
}
Wait-ForHttp 'api' "http://localhost:$BackendPort/health" | Out-Null
Write-Host "  OK api ready at http://localhost:$BackendPort"

# Collab: needed for live document co-editing.
$env:COLLAB_PORT = "$CollabPort"
$env:COLLAB_SECRET = $CollabSecret
$env:MULTICA_API_URL = "http://127.0.0.1:$CollabCallbackPort"
$env:MULTICA_CDN_DOMAIN = $CdnDomain
if (-not (Test-OwnsPort 'collab' (Get-PortOwner $CollabPort))) {
    Ensure-PortFree 'collab' $CollabPort
    Start-Detached 'collab' $pnpmCmd @('dev:collab') $RepoRoot
}
Wait-ForHttp 'collab' "http://localhost:$CollabPort/health" | Out-Null
Write-Host "  OK collab ready at http://localhost:$CollabPort"

# Web: Next.js dev server.
if (-not (Test-OwnsPort 'web' (Get-PortOwner $FrontendPort))) {
    Ensure-PortFree 'web' $FrontendPort
    Start-Detached 'web' $pnpmCmd @('dev:web') $RepoRoot
}
Wait-ForHttp 'web' "http://localhost:$FrontendPort" 240 | Out-Null
Write-Host "  OK web ready at http://localhost:$FrontendPort"

# CLI profile: authenticate once (dev code 888888) if missing or token expired.
$ServerUrl = "http://localhost:$BackendPort"
$DevEmail = if ($envValues['MULTICA_DEV_EMAIL']) { $envValues['MULTICA_DEV_EMAIL'] } else { 'dev@localhost' }
$DevCode = if ($envValues['MULTICA_DEV_VERIFICATION_CODE']) { $envValues['MULTICA_DEV_VERIFICATION_CODE'] } else { '888888' }
$NeedsLogin = $true
$existing = Read-ProfileConfig $ConfigPath
if ($existing -and $existing.token) {
    try {
        Invoke-WebRequest -Uri "$ServerUrl/api/me" -Headers @{ Authorization = "Bearer $($existing.token)" } `
            -TimeoutSec 5 -UseBasicParsing -ErrorAction Stop | Out-Null
        $NeedsLogin = $false
    } catch { }
}
if ($NeedsLogin) {
    Write-Host '  authenticating CLI profile...'
    New-Item -ItemType Directory -Force -Path $ProfileDir | Out-Null
    Invoke-JsonPost "$ServerUrl/auth/send-code" "{`"email`":`"$DevEmail`"}" | Out-Null
    $verify = Invoke-JsonPost "$ServerUrl/auth/verify-code" "{`"email`":`"$DevEmail`",`"code`":`"$DevCode`"}"
    $pat = (Invoke-JsonPost "$ServerUrl/api/tokens" '{"name":"dev-env","expires_in_days":365}' `
        @{ Authorization = "Bearer $($verify.token)" }).token
    $ws = (Invoke-JsonPost "$ServerUrl/api/workspaces" '{"name":"Dev","slug":"dev"}' `
        @{ Authorization = "Bearer $pat" }).id
    if (-not $ws) {
        $list = Invoke-RestMethod -Uri "$ServerUrl/api/workspaces" -Headers @{ Authorization = "Bearer $pat" }
        $ws = ($list | Where-Object { $_.slug -eq 'dev' } | Select-Object -First 1).id
    }
    if (-not $ws) { throw 'Could not find or create the dev workspace.' }
    $cfg = [ordered]@{
        server_url      = $ServerUrl
        app_url         = "http://localhost:$FrontendPort"
        token           = $pat
        workspace_id    = $ws
        workspaces_root = $WorkspacesRoot
    }
    Write-Utf8NoBom $ConfigPath ($cfg | ConvertTo-Json -Depth 3)
}

# Onboarding gate: users.onboarded_at (not workspace count) is the source of
# truth for /onboarding. Creating a workspace via the API leaves it NULL, so
# mark onboarding complete when a workspace already exists.
$profileCfg = Read-ProfileConfig $ConfigPath
$pat = $profileCfg.token
$me = Invoke-RestMethod -Uri "$ServerUrl/api/me" -Headers @{ Authorization = "Bearer $pat" } -TimeoutSec 10
if (-not $me.onboarded_at) {
    $wsList = Invoke-RestMethod -Uri "$ServerUrl/api/workspaces" -Headers @{ Authorization = "Bearer $pat" } -TimeoutSec 10
    $firstWs = @($wsList) | Select-Object -First 1
    if ($firstWs) {
        $completeBody = @{ completion_path = 'skip_existing'; workspace_id = $firstWs.id } | ConvertTo-Json -Compress
        Invoke-JsonPost "$ServerUrl/api/me/onboarding/complete" $completeBody @{ Authorization = "Bearer $pat" } | Out-Null
        Write-Host "  marked onboarding complete (workspace $($firstWs.slug))"
    }
}

# Daemon: build multica.exe explicitly (Windows resolves extensionless bin/multica
# to a stale .exe if one exists), align commit with the backend, then start.
Push-Location (Join-Path $RepoRoot 'server')
try {
    $buildOut = Invoke-Native 'go' @('build', '-ldflags', "-X main.buildCommit=$CommitFull", '-o', 'bin/multica.exe', './cmd/multica')
    if ($LASTEXITCODE -ne 0) { throw "go build ./cmd/multica failed: $buildOut" }
} finally { Pop-Location }
Clear-IdentityEnv
$env:MULTICA_WORKSPACES_ROOT = $WorkspacesRoot
$daemonStatus = Invoke-DaemonCli @('daemon', 'status', '--profile', $Profile, '--output', 'json') -Quiet
$running = $false
try {
    $parsed = $daemonStatus | ConvertFrom-Json
    if ($parsed.status -eq 'running' -or $parsed.status -eq 'starting') { $running = $true }
    if ($running -and $parsed.cli_commit -ne $CommitFull) {
        Write-Host "  restarting stale daemon (commit $($parsed.cli_commit))"
        Invoke-DaemonCli @('daemon', 'stop', '--force', '--profile', $Profile) -Quiet | Out-Null
        $running = $false
    }
} catch { }
if (-not $running) {
    Invoke-DaemonCli @('daemon', 'start', '--profile', $Profile)
}
$finalStatus = (Invoke-DaemonCli @('daemon', 'status', '--profile', $Profile, '--output', 'json') -Quiet) | ConvertFrom-Json
if ($finalStatus.status -ne 'running') { throw "Daemon is '$($finalStatus.status)'. Check $ProfileDir\daemon.log" }

Write-Host ''
Write-Host '==> Ready'
Write-Host "  API:      $ServerUrl  (commit $CommitShort)"
Write-Host "  Web:      http://localhost:$FrontendPort"
Write-Host "  Collab:   http://localhost:$CollabPort"
Write-Host "  Daemon:   $Profile (pid $($finalStatus.pid), commit $($CommitShort))"
Write-Host "  Login:    $DevEmail / $DevCode"
Write-Host "  Logs:     $script:LogDir"
Write-Host "  Stop:     powershell -ExecutionPolicy Bypass -File scripts\dev-windows.ps1 -Stop"
