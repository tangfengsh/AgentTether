[CmdletBinding()]
param(
    [string] $Domain,
    [string] $InstallDir,
    [switch] $ChooseDirectory,
    [switch] $UpgradeOnly,
    [ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+$')]
    [string] $UpdaterExpectedVersion,
    [switch] $KeepExistingPath,
    [switch] $DatabaseOnSystemDrive,
    [ValidateRange(1, 65535)]
    [int] $PublicPort = 9001,
    [string] $ExistingHubFile,
    [string] $FromDockerContainer,
    [string] $LegacyStateDirectory,
    [ValidateRange(1, 65535)]
    [int] $AdminPort = 18443,
    [ValidateRange(1, 65535)]
    [int] $ProxyPort = 18081
)

Set-StrictMode -Version Latest
if ($UpdaterExpectedVersion -and -not $UpgradeOnly) { throw 'UpdaterExpectedVersion requires UpgradeOnly.' }
$ErrorActionPreference = 'Stop'

# Resolve the initiating user's profile before a UAC prompt can switch accounts.
if (-not $LegacyStateDirectory) { $LegacyStateDirectory = Join-Path $env:LOCALAPPDATA 'AgentTether\Hub' }
$LegacyStateDirectory = [IO.Path]::GetFullPath($LegacyStateDirectory)
$administrator = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $administrator.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    if ($UpdaterExpectedVersion) { throw 'The scheduled updater must already run as administrator.' }
    $forward = @('-NoLogo', '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $PSCommandPath)
    foreach ($name in $PSBoundParameters.Keys) {
        if ($name -in @('ChooseDirectory','UpgradeOnly','KeepExistingPath','DatabaseOnSystemDrive') -and $PSBoundParameters[$name]) { $forward += "-$name" }
        if ($name -in @('InstallDir','Domain','PublicPort','ExistingHubFile','FromDockerContainer','AdminPort','ProxyPort')) {
            $value = [string] $PSBoundParameters[$name]
            if ($name -eq 'ExistingHubFile') { $value = [IO.Path]::GetFullPath($value) }
            $forward += @("-$name", $value)
        }
    }
    $forward += @('-LegacyStateDirectory', $LegacyStateDirectory)
    $arguments = foreach ($value in $forward) {
        if ($value -match '["\r\n]') { throw 'Invalid character in installer argument.' }
        '"' + ($value -replace '(\\+)$', '$1$1') + '"'
    }
    $powershell = Join-Path ([Environment]::SystemDirectory) 'WindowsPowerShell\v1.0\powershell.exe'
    $child = Start-Process -Verb RunAs -FilePath $powershell -ArgumentList ($arguments -join ' ') -Wait -PassThru
    if ($child.ExitCode -eq 0 -and -not $UpgradeOnly) {
        Write-Host "Primary Hub installed. Activation file: $(Join-Path $PSScriptRoot '..\dist\Dual-Hub-Activation.env')"
    }
    exit $child.ExitCode
}

function Read-Settings([string] $Path) {
    $values = @{}
    if (Test-Path -LiteralPath $Path -PathType Leaf) {
        foreach ($line in Get-Content -LiteralPath $Path -Encoding UTF8) {
            if ($line -match '^([A-Z0-9_]+)=(.*)$') {
                $values[$Matches[1]] = $Matches[2]
            }
        }
    }
    return $values
}

function Write-Settings([string] $Path, $Values) {
    $temp = "$Path.$([Guid]::NewGuid().ToString('N')).tmp"
    try {
        $lines = $Values.GetEnumerator() | ForEach-Object { "$($_.Key)=$($_.Value)" }
        [IO.File]::WriteAllText($temp, (($lines -join "`n") + "`n"), [Text.UTF8Encoding]::new($false))
        if ([IO.File]::Exists($Path)) {
            [IO.File]::Replace($temp, $Path, [NullString]::Value)
        } else {
            [IO.File]::Move($temp, $Path)
        }
    } finally {
        if ([IO.File]::Exists($temp)) {
            [IO.File]::Delete($temp)
        }
    }
}

function New-HubToken([string] $Binary) {
    $token = & $Binary token
    if ($LASTEXITCODE -ne 0 -or $token -cnotmatch '^[A-Za-z0-9_-]{43}$') {
        throw 'Could not generate a Hub token.'
    }
    return $token
}

function Test-HttpsOrigin([string] $Value) {
    return $Value -match '\Ahttps://([a-zA-Z0-9.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?\z'
}

function Open-PrimaryUpdateProgress {
    if (-not $UpdaterExpectedVersion -or $env:AGENTTETHER_CLUSTER_STANDBY_WEB_URL -cne $standbyWeb) { return }
    try {
        # The existing SYSTEM updater provides these credentials and journals the job before launching the signed script.
        $journal = Get-Content -LiteralPath (Join-Path (Split-Path -Parent $ExistingHubFile) 'status.json') -Raw | ConvertFrom-Json
        $pair = $env:AGENTTETHER_CLUSTER_KEY
        if ($journal.state -cne 'installing' -or $journal.target -cne $UpdaterExpectedVersion -or
            $journal.id -cnotmatch '^[A-Za-z0-9_-]{43}$' -or $pair -cnotmatch '^[A-Za-z0-9_-]{43}$') { return }
        $key = [Convert]::FromBase64String($pair.Replace('-', '+').Replace('_', '/') + '=')
        $mac = [Security.Cryptography.HMACSHA256]::new($key)
        try { $token = [Convert]::ToBase64String($mac.ComputeHash([Text.Encoding]::UTF8.GetBytes('AgentTether/primary-update/v1'))) }
        finally { $mac.Dispose() }
        Add-Type -AssemblyName System.Net.Http
        $handler = [Net.Http.HttpClientHandler]::new()
        $handler.AllowAutoRedirect = $false
        $client = [Net.Http.HttpClient]::new($handler)
        $client.Timeout = [TimeSpan]::FromSeconds(3)
        $client.DefaultRequestHeaders.Authorization = [Net.Http.Headers.AuthenticationHeaderValue]::new(
            'Bearer', $token.TrimEnd('=').Replace('+', '-').Replace('/', '_'))
        return @{ Client = $client; Job = $journal.id; Requests = [Collections.Generic.List[object]]::new() }
    } catch {
        Write-Warning 'The standby upgrade progress connection could not be initialized.'
    }
}

function Set-PrimaryUpdateStep([string] $Step, [string] $FailedStep = '', [int] $ScriptLine = 0, [string] $Failure = '') {
    $script:primaryUpdateStep = $Step
    if (-not $UpdaterExpectedVersion) { return }
    $detail = if ($FailedStep) { " (failed at $FailedStep)" } else { '' }
    Write-Host ("{0:o} Primary Hub update: {1}{2}" -f [DateTime]::UtcNow, $Step, $detail)
    if (-not $progressConnection) { return }
    try {
        $body = @{ jobId = $progressConnection.Job; state = 'installing'; step = $Step; failedStep = $FailedStep; scriptLine = $ScriptLine; failure = $Failure } | ConvertTo-Json -Compress
        $content = [Net.Http.StringContent]::new($body, [Text.Encoding]::UTF8, 'application/json')
        $request = $progressConnection.Client.PostAsync("$standbyWeb/v1/hub-pair/primary-update", $content)
        $progressConnection.Requests.Add(@{ Task = $request; Content = $content })
    } catch {
        Write-Warning 'Could not send this upgrade step to the standby Hub.'
    }
}

function Close-PrimaryUpdateProgress {
    if (-not $progressConnection) { return }
    try {
        $requests = [Threading.Tasks.Task[]] @($progressConnection.Requests | ForEach-Object { $_.Task })
        [void][Threading.Tasks.Task]::WaitAll($requests, 3000)
    } catch {
        Write-Warning 'Some upgrade steps could not reach the standby Hub.'
    } finally {
        $progressConnection.Client.Dispose()
        foreach ($request in $progressConnection.Requests) {
            if ($request.Task.Status -eq 'RanToCompletion') { $request.Task.Result.Dispose() }
            $request.Content.Dispose()
        }
    }
}

function Assert-PortAvailable([int] $Port) {
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $Port)
    $listener.Server.ExclusiveAddressUse = $true
    try { $listener.Start() }
    catch { throw "Local TCP $Port is occupied. Choose an available listener port." }
    finally { $listener.Stop() }
}

function Assert-HubDatabase([string] $Path) {
    $stream = [IO.File]::OpenRead($Path)
    try {
        $header = New-Object byte[] 16
        if ($stream.Read($header, 0, 16) -ne 16 -or [Text.Encoding]::ASCII.GetString($header) -cne "SQLite format 3`0") {
            throw "Missing the original SQLite database header at $Path."
        }
    } finally { $stream.Dispose() }
}

function Get-Setting($Values, [string] $Name, [string] $Legacy) {
    if ($Values[$Name]) { return $Values[$Name] }
    return $Values[$Legacy]
}

# Import a cold copy into a new directory. Publishing it with one rename keeps
# a failed copy, or a competing installer, from opening a partial database.
function Import-StoppedPrimary([string] $Container, [string] $Destination) {
    if ($Container -notmatch '\A[a-zA-Z0-9][a-zA-Z0-9_.-]*\z') { throw 'Specify one source container by name or ID.' }
    if (Test-Path -LiteralPath $Destination) { throw "Native state already exists at $Destination. Inspect it before importing." }
    $json = & docker container inspect $Container
    if ($LASTEXITCODE -ne 0) { throw 'Could not inspect the source Hub container.' }
    $old = @($json -join "`n" | ConvertFrom-Json)[0]
    $envMap = @{}
    foreach ($line in $old.Config.Env) {
        if ($line -match '^(AGENTTETHER_[A-Z0-9_]+)=(.*)$') { $envMap[$Matches[1]] = $Matches[2] }
    }
    $role = Get-Setting $envMap 'AGENTTETHER_CLUSTER_ROLE' 'AGENTTETHER_CLUSTER_NODE'
    $sourceIdentity = Get-Setting $envMap 'AGENTTETHER_CLUSTER_HUB_IDENTITY' 'AGENTTETHER_CLUSTER_WORKER_IDENTITY'
    $primary = Get-Setting $envMap 'AGENTTETHER_CLUSTER_PRIMARY_HUB_URL' 'AGENTTETHER_CLUSTER_HOME_WORKER'
    $primaryWeb = Get-Setting $envMap 'AGENTTETHER_CLUSTER_PRIMARY_WEB_URL' 'AGENTTETHER_CLUSTER_HOME_WEB'
    $peer = Get-Setting $envMap 'AGENTTETHER_CLUSTER_STANDBY_HUB_URL' 'AGENTTETHER_CLUSTER_OFFICE_WORKER'
    $peerWeb = Get-Setting $envMap 'AGENTTETHER_CLUSTER_STANDBY_WEB_URL' 'AGENTTETHER_CLUSTER_OFFICE_WEB'
    if (-not $peerWeb) { $peerWeb = $peer }
    if ($role -notin @('primary', 'home') -or $sourceIdentity -cne $identity -or
        [string] $peer -cne [string] $standbyUrl -or $peerWeb -cne $standbyWeb) {
        throw 'This container must be the existing primary for the standby Hub in this package.'
    }
    if (-not (Test-HttpsOrigin $primary) -or ($primaryWeb -and $primaryWeb -ne $primary) -or
        $envMap['AGENTTETHER_MOBILE_WEB_URL'] -ne $primary -or $envMap['AGENTTETHER_WORKER_TUNNEL_URL'] -ne $primary -or
        ($Domain -and ([Uri] $primary).Host -ne $Domain) -or ($publicPortSpecified -and ([Uri] $primary).Port -ne $PublicPort)) {
        throw 'Check the old primary public URLs. This migration preserves the existing shared HTTPS domain and port.'
    }
    if ($envMap['AGENTTETHER_DB'] -ne '/data/agenttether.db' -or
        $envMap['AGENTTETHER_LOCAL_ADMIN_TLS_DIR'] -ne '/data/admin-tls' -or
        $envMap['AGENTTETHER_CLUSTER_KEY'] -cnotmatch '^[A-Za-z0-9_-]{43}$' -or -not $envMap['AGENTTETHER_ADMIN_TOKEN']) {
        throw 'Expected the original database, admin CA, token and pair key from the external-proxy installation.'
    }
    $stateFormat = '{{.State.Status}} {{.State.StartedAt}}'
    $stopped = & docker container inspect --format $stateFormat $old.Id
    if ($LASTEXITCODE -ne 0 -or $old.State.Status -ne 'exited' -or $stopped -notlike 'exited *') {
        throw "Stop the source Hub with docker stop $Container before importing."
    }
    $seed = [ordered] @{
        AGENTTETHER_PUBLIC_URL = $envMap['AGENTTETHER_PUBLIC_URL']
        AGENTTETHER_CLUSTER_ROLE = 'primary'
        AGENTTETHER_CLUSTER_KEY = $envMap['AGENTTETHER_CLUSTER_KEY']
        AGENTTETHER_ADMIN_TOKEN = $envMap['AGENTTETHER_ADMIN_TOKEN']
        AGENTTETHER_CLUSTER_HUB_IDENTITY = $sourceIdentity
        AGENTTETHER_CLUSTER_PRIMARY_HUB_URL = $primary
        AGENTTETHER_CLUSTER_STANDBY_HUB_URL = $peer
        AGENTTETHER_CLUSTER_STANDBY_WEB_URL = $peerWeb
    }
    if ($old.HostConfig.PortBindings) {
        $published = $old.HostConfig.PortBindings.PSObject.Properties['18081/tcp']
        if ($published -and $published.Value -and $published.Value.Count -eq 1 -and $published.Value[0].HostPort) {
            $seed['AGENTTETHER_MOBILE_WEB_LISTEN'] = "127.0.0.1:$($published.Value[0].HostPort)"
        }
    }
    foreach ($name in $portableSettings) { if ($envMap[$name]) { $seed[$name] = $envMap[$name] } }
    $parent = Split-Path -Parent $Destination
    $stage = Join-Path $parent ("hub-import-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $stage -Force | Out-Null
    try {
        Assert-HubLocation $stage $true
        & docker cp "$($old.Id):/data/." $stage
        if ($LASTEXITCODE -ne 0) { throw 'Could not copy the complete stopped Hub data directory.' }
        $sourceState = & docker container inspect --format $stateFormat $old.Id
        if ($LASTEXITCODE -ne 0 -or $sourceState -cne $stopped) {
            throw 'The source Hub changed during the copy. Stop it before retrying.'
        }
        Assert-HubDatabase (Join-Path $stage 'agenttether.db')
        foreach ($file in @('admin-tls/root.crt', 'admin-tls/authority.pem')) {
            if (-not [IO.File]::Exists((Join-Path $stage $file))) { throw "Missing $file in the old primary Hub." }
        }
        Write-Settings (Join-Path $stage 'hub.env') $seed
        [IO.Directory]::Move($stage, $Destination)
    } finally { if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force } }
}

$bundle = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$assets = Join-Path $bundle 'hub-native'
$architecture = $env:PROCESSOR_ARCHITEW6432
if (-not $architecture) { $architecture = $env:PROCESSOR_ARCHITECTURE }
$suffix = switch ($architecture) {
    'AMD64' { 'amd64' }
    'ARM64' { 'arm64' }
    default { throw 'The native Hub supports Windows x64 and Arm64.' }
}
$source = Join-Path $assets "agenttether-hub-windows-$suffix.exe"
if (-not (Test-Path -LiteralPath $source -PathType Leaf) -or
    -not (Test-Path -LiteralPath (Join-Path $assets 'web/index.html') -PathType Leaf) -or
    -not (Test-Path -LiteralPath (Join-Path $assets 'AgentTether-Windows-x64.zip') -PathType Leaf)) {
    throw 'Extract the full AgentTether-Dual-Hub.zip first.'
}
if (-not $ExistingHubFile) {
    $ExistingHubFile = Join-Path $bundle 'Existing-Hub.env'
    if (-not (Test-Path -LiteralPath $ExistingHubFile -PathType Leaf)) {
        $ExistingHubFile = Join-Path $bundle '.agenttether/Existing-Hub.env'
    }
}
$standby = Read-Settings $ExistingHubFile
$identity = $standby['AGENTTETHER_PUBLIC_URL']
$standbyWeb = $standby['AGENTTETHER_MOBILE_WEB_URL']
$standbyUrl = $standby['AGENTTETHER_WORKER_TUNNEL_URL']
if (-not (Test-HttpsOrigin $identity) -or -not (Test-HttpsOrigin $standbyWeb) -or
    ($standbyUrl -and -not (Test-HttpsOrigin $standbyUrl))) {
    throw 'The existing Hub settings need its HTTPS identity and browser address.'
}
$progressConnection = Open-PrimaryUpdateProgress
Set-PrimaryUpdateStep 'preparing'

# Only a machine-protected binary and configuration may be executed as SYSTEM.
$machine = [Microsoft.Win32.RegistryKey]::OpenBaseKey('LocalMachine', 'Registry64')
try {
    $windows = $machine.OpenSubKey('SOFTWARE\Microsoft\Windows\CurrentVersion')
    try { $programs = $windows.GetValue('ProgramFilesDir') } finally { $windows.Dispose() }
} finally { $machine.Dispose() }
$controlRoot = Join-Path $programs 'AgentTether Primary Hub'
$taskName = 'AgentTether Primary Hub'
$updaterTaskName = 'AgentTether Primary Hub Updater'

function Get-HubDirectoryUnsafeRights([bool] $VolumeRoot, [bool] $InstallRoot) {
    $rights = [Security.AccessControl.FileSystemRights]'DeleteSubdirectoriesAndFiles,ChangePermissions,TakeOwnership'
    # Delete and WriteAttributes on the NTFS volume root itself do not permit
    # removal of a protected child. For ordinary ancestors, keep checking both.
    if (-not $VolumeRoot) {
        $rights = $rights -bor [Security.AccessControl.FileSystemRights]'Delete,WriteAttributes'
    }
    if ($InstallRoot) {
        $rights = $rights -bor [Security.AccessControl.FileSystemRights]'WriteData,AppendData,WriteExtendedAttributes'
    }
    return $rights
}

function Assert-MountedNtfsVolume([string] $Letter) {
    # Query this mount directly. Enumerating Win32_Volume can time out
    # on a busy primary long before the installer reaches the service.
    $volume = [IO.DriveInfo]::new($Letter + '\')
    if ($volume.DriveType -ne [IO.DriveType]::Fixed -or -not $volume.IsReady -or $volume.DriveFormat -ne 'NTFS') {
        throw "Choose a mounted local NTFS volume. Check $Letter."
    }
    if (-not ('AgentTether.NativeVolumes' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;

namespace AgentTether {
    public static class NativeVolumes {
        [DllImport("kernel32.dll", CharSet = CharSet.Unicode)]
        private static extern uint QueryDosDevice(string name, StringBuilder target, uint capacity);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern bool GetVolumeNameForVolumeMountPoint(string mount, StringBuilder target, uint capacity);

        public static string VolumeName(string mount) {
            var value = new StringBuilder(128);
            return GetVolumeNameForVolumeMountPoint(mount, value, (uint)value.Capacity) ? value.ToString() : null;
        }

        public static bool SameTarget(string driveLetter, string volumeName) {
            var drive = new StringBuilder(32768);
            var volume = new StringBuilder(32768);
            return QueryDosDevice(driveLetter, drive, (uint)drive.Capacity) != 0 &&
                QueryDosDevice(volumeName, volume, (uint)volume.Capacity) != 0 &&
                string.Equals(drive.ToString(), volume.ToString(), StringComparison.OrdinalIgnoreCase);
        }
    }
}
'@
    }
    # Check that this user's drive letter resolves to the real system volume
    # before the same path is handed to a task running in session zero.
    $volumeID = [AgentTether.NativeVolumes]::VolumeName($Letter + '\')
    if (-not $volumeID -or $volumeID -notmatch '^\\\\\?\\Volume\{[a-fA-F0-9-]+\}\\$') { throw "Cannot verify the mounted volume for $Letter." }
    $volumeName = $volumeID.Substring(4).TrimEnd('\')
    if (-not [AgentTether.NativeVolumes]::SameTarget($Letter, $volumeName)) {
        throw "Use a system-mounted drive instead of a per-user drive mapping. Check $Letter."
    }
}

$trustedHubOwners = @('S-1-5-18','S-1-5-32-544','S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464')

function Assert-HubEntry($Item, $UnsafeRights, [bool] $IncludeInheritance) {
    if ($Item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Choose a path without reparse points. Check $Item." }
    $acl = Get-Acl -LiteralPath $Item.FullName
    if ($acl.GetOwner([Security.Principal.SecurityIdentifier]).Value -notin $trustedHubOwners) {
        throw "Choose a directory owned by SYSTEM or local administrators. Check $Item."
    }
    foreach ($rule in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
        $inheritOnly = $rule.PropagationFlags -band [Security.AccessControl.PropagationFlags]::InheritOnly
        $sid = $rule.IdentityReference.Value
        # CREATOR OWNER is an inheritance placeholder. Each actual owner is
        # checked on the directory or file on which the resulting rule applies.
        if ($inheritOnly -and $sid -eq 'S-1-3-0') { continue }
        if ($rule.AccessControlType -eq 'Allow' -and $sid -notin $trustedHubOwners -and
            ($IncludeInheritance -or -not $inheritOnly) -and
            ($rule.FileSystemRights -band $UnsafeRights)) {
            throw "Existing permissions at $Item do not protect the Hub files. Choose a directory with suitable permissions."
        }
    }
}

# The installer only reads ACLs. Administrator-supplied permissions determine
# the protection of the runtime and its database, configuration and credentials.
function Assert-HubLocation([string] $Path, [bool] $PrivateData, [switch] $ParentOnly) {
    if ($Path -notmatch '^[A-Za-z]:\\' -or $Path.Substring(3) -match '[:*?"<>|/\x00-\x1f]|(^|\\)(\.|\.\.)(\\|$)|[. ](\\|$)' -or
        $Path.TrimEnd('\').Length -le 3 -or [IO.Path]::GetFullPath($Path).TrimEnd('\') -ne $Path.TrimEnd('\')) {
        throw 'Choose an absolute directory on a fixed local drive, for example D:\AgentTether.'
    }
    $drive = [IO.DriveInfo]::new([IO.Path]::GetPathRoot($Path))
    if ($drive.DriveType -ne 'Fixed' -or $drive.DriveFormat -notin @('NTFS','ReFS')) { throw 'Choose a fixed NTFS or ReFS drive.' }
    $folder = [IO.DirectoryInfo]::new($Path)
    if ($ParentOnly) { $folder = $folder.Parent }
    if (-not $folder.Exists) { throw "Installation directory or parent is missing. Check $folder." }
    while ($folder) {
        $atVolumeRoot = $null -eq $folder.Parent -and $drive.DriveFormat -eq 'NTFS'
        if ($atVolumeRoot) { Assert-MountedNtfsVolume $drive.Name.TrimEnd('\') }
        $isInstallRoot = $folder.FullName -eq $Path
        $rights = Get-HubDirectoryUnsafeRights $atVolumeRoot $isInstallRoot
        if ($isInstallRoot -and $PrivateData) { $rights = $rights -bor [Security.AccessControl.FileSystemRights]::ReadData }
        Assert-HubEntry $folder $rights $isInstallRoot
        $folder = $folder.Parent
    }
}

function Initialize-HubLocation([string] $Path) {
    if (-not [IO.Directory]::Exists($Path)) {
        Assert-HubLocation $Path $false -ParentOnly
        $parent = [IO.Path]::GetDirectoryName($Path)
        $candidate = Join-Path $parent ('agenttether-directory-' + [Guid]::NewGuid().ToString('N'))
        # CreateDirectory uses the parent's existing ACL inheritance.
        [void][IO.Directory]::CreateDirectory($candidate)
        try {
            Assert-HubLocation $candidate $true
            [IO.Directory]::Move($candidate, $Path)
        } catch {
            throw "Could not prepare $Path using inherited permissions. $($_.Exception.Message)"
        } finally {
            if ([IO.Directory]::Exists($candidate)) {
                try { [IO.Directory]::Delete($candidate) }
                catch { Write-Warning "Could not remove the temporary directory at $candidate." }
            }
        }
    }
    Assert-HubLocation $Path $true
}

function Assert-HubTree([string] $Directory) {
    $rights = (Get-HubDirectoryUnsafeRights $false $true) -bor [Security.AccessControl.FileSystemRights]::ReadData
    foreach ($item in Get-ChildItem -LiteralPath $Directory -Force) {
        Assert-HubEntry $item $rights $item.PSIsContainer
        if ($item.PSIsContainer) { Assert-HubTree $item.FullName }
    }
}

function Copy-HubFile([string] $Source, [string] $Destination) {
    $reader = [IO.File]::OpenRead($Source)
    try {
        $writer = [IO.File]::Open($Destination, 'CreateNew', 'Write', 'None')
        try { $reader.CopyTo($writer) } finally { $writer.Dispose() }
    } finally { $reader.Dispose() }
}

function Get-PinnedHubDirectory($Action) {
    $executable = ([string] $Action.Execute).Trim('"')
    if ($executable -notmatch '^[A-Za-z]:\\') { return $null }
    if ((Split-Path -Parent (Split-Path -Parent $executable)) -ne $controlRoot -or
        (Split-Path -Leaf (Split-Path -Parent $executable)) -notmatch '^boot-[a-f0-9]{32}$' -or
        (Split-Path -Leaf $executable) -ne 'agenttether-hub.exe') { return $null }
    if (([string] $Action.Arguments) -notmatch '^--boot-native-hub "([^"\r\n]+)" "[0-9a-f]{8}-[0-9a-f]{16}"$') {
        throw 'Unexpected arguments on the pinned Hub task.'
    }
    return $Matches[1]
}

function Start-HubPin([string] $Executable, [string] $Directory) {
    # The pipe keeps the directory handles alive through the transaction.
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.FileName = $Executable
    $start.Arguments = '--pin-native-hub "{0}"' -f $Directory
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $process = [Diagnostics.Process]::Start($start)
    try {
        $result = $process.StandardOutput.ReadLineAsync()
        if (-not $result.Wait(900000)) { throw 'Timed out checking the existing Hub directory.' }
        if ($result.Result -cnotmatch '^[0-9a-f]{8}-[0-9a-f]{16}$') {
            $process.StandardInput.Close()
            if (-not $process.WaitForExit(1000)) { $process.Kill() }
            throw "Unable to secure the existing Hub directory: $($process.StandardError.ReadToEnd())"
        }
        return @{ Process = $process; Identity = $result.Result }
    } catch {
        $process.StandardInput.Close()
        if (-not $process.WaitForExit(1000)) { $process.Kill() }
        $process.Dispose()
        throw
    }
}

function Assert-HubStaging([string] $Path) {
    if ($pin) {
        # The helper already holds the installed directory and its ancestors.
        $rights = (Get-HubDirectoryUnsafeRights $false $true) -bor [Security.AccessControl.FileSystemRights]::ReadData
        Assert-HubEntry (Get-Item -LiteralPath $Path -Force) $rights $true
    } else {
        Assert-HubLocation $Path $true
    }
}

function New-PrivateHubDirectory([string] $Directory) {
    if (Test-Path -LiteralPath $Directory) { throw 'The new private Hub directory already exists.' }
    $acl = [Security.AccessControl.DirectorySecurity]::new()
    $acl.SetAccessRuleProtection($true, $false)
    foreach ($sid in @('S-1-5-18','S-1-5-32-544')) {
        $updaterPrincipal = [Security.Principal.SecurityIdentifier]::new($sid)
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
            $updaterPrincipal, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow'))
    }
    $acl.SetOwner([Security.Principal.SecurityIdentifier]::new('S-1-5-32-544'))
    [void][IO.Directory]::CreateDirectory($Directory, $acl)
    Assert-HubLocation $Directory $true
}

# Only the protected machine directory is an allowed second database
# location. Never follow a custom path supplied in old settings.
function Get-ManagedDatabaseDirectory([string] $Path, [string] $Root) {
    $directory = [IO.Path]::GetDirectoryName($Path)
    if (-not $directory -or [IO.Path]::GetDirectoryName($directory) -ne $Root -or
        [IO.Path]::GetFileName($directory) -cnotmatch '^database-[a-f0-9]{32}$' -or
        $Path -ne (Join-Path $directory 'agenttether.db')) {
        throw 'Unexpected managed primary database path.'
    }
    return $directory
}

function Prepare-HubUpdater([string] $Directory) {
    New-PrivateHubDirectory $Directory
    Copy-HubFile $source (Join-Path $Directory 'agenttether-hub.exe')
    Copy-HubFile (Join-Path $adminTls 'root.crt') (Join-Path $Directory 'root.crt')
    Write-Settings (Join-Path $Directory 'updater.env') ([ordered] @{
        AGENTTETHER_CLUSTER_KEY = $pairKey
        AGENTTETHER_CLUSTER_STANDBY_WEB_URL = $standbyWeb
        AGENTTETHER_PUBLIC_URL = $adminUrl
    })
    Write-Settings (Join-Path $Directory 'Existing-Hub.env') ([ordered] @{
        AGENTTETHER_PUBLIC_URL = $identity
        AGENTTETHER_MOBILE_WEB_URL = $standbyWeb
        AGENTTETHER_WORKER_TUNNEL_URL = $standbyUrl
        AGENTTETHER_WORKER_LAN_URL = $lan
        AGENTTETHER_WORKER_INVITE_CERT_BASE64 = $certificate
    })
}

function Get-InstalledHubDirectory($Task) {
    $actions = @($Task.Actions)
    if ($actions.Count -ne 1) { throw 'Unexpected actions in the existing Hub task.' }
    $act = $actions[0]
    $pinned = Get-PinnedHubDirectory $act
    if ($pinned) {
        if ($pinned -ne $previousState) { throw 'The pinned Hub task and recorded location differ.' }
        return $pinned
    }
    $exe = ([string]$act.Execute).Trim('"')
    $name = [IO.Path]::GetFileName($exe)
    if ($name -in @('agenttether-hub.exe','start-hub.cmd')) {
        $path = $exe
    } elseif ($name -in @('cmd','cmd.exe') -and ([string]$act.Arguments).Trim() -match '^(?:(?:/d|/s)\s+)*/c\s+"*(?<script>[^"&|<>\r\n]*start-hub\.cmd)"*$') {
        $path = $Matches.script
    } else { throw 'The registered Hub task points to an unrecognized application. The task was left in place.' }
    if (-not [IO.Path]::IsPathRooted($path)) {
        if (-not $act.WorkingDirectory -or -not [IO.Path]::IsPathRooted($act.WorkingDirectory)) { throw 'Cannot locate the existing Hub working directory.' }
        $path = Join-Path $act.WorkingDirectory $path
    }
    $dir = [IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($path))
    if ($dir -ne $previousState -and $dir -ne $LegacyStateDirectory -and $dir -notlike '*\AppData\Local\AgentTether\Hub') {
        throw 'Unexpected existing Hub directory. Use -LegacyStateDirectory with its verified location.'
    }
    if ($name -eq 'agenttether-hub.exe') {
        if (([string]$act.Arguments).Trim() -notmatch '^--env-file\s+(?:"([^"]+)"|([^"\s]+))$') { throw 'Unrecognized configuration in the existing Hub task.' }
        $config = $Matches[1]
        if (-not $config) { $config = $Matches[2] }
        if (-not [IO.Path]::IsPathRooted($config)) { $config = Join-Path $act.WorkingDirectory $config }
        if ([IO.Path]::GetFullPath($config) -ne (Join-Path $dir 'hub.env')) { throw 'The registered Hub uses a different settings file. Inspect it before upgrading.' }
    }
    return $dir
}

function Get-HubProcessIds([string] $Executable, [switch] $SystemSession) {
    $name = [IO.Path]::GetFileNameWithoutExtension($Executable)
    foreach ($process in [Diagnostics.Process]::GetProcessesByName($name)) {
        try {
            if ($SystemSession -and $process.SessionId -ne 0) { continue }
            if ($process.MainModule.FileName -eq $Executable) { $process.Id }
        } catch {
            if (-not $process.HasExited) { throw }
        } finally {
            $process.Dispose()
        }
    }
}

function Wait-HubStopped([string] $Executable) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    do {
        if (-not (Get-HubProcessIds $Executable)) { return }
        Start-Sleep -Milliseconds 250
    } while ($timer.Elapsed.TotalSeconds -lt 10)
    throw "The original Hub at $executable is still running. No cold copy was made."
}

Set-PrimaryUpdateStep 'check_location'
Assert-HubLocation $programs $false
[void][IO.Directory]::CreateDirectory($controlRoot)
Assert-HubLocation $controlRoot $false
$writeRights = Get-HubDirectoryUnsafeRights $false $true
foreach ($bookkeepingFile in @('install.lock', 'install-location.env')) {
    $item = Get-Item -LiteralPath (Join-Path $controlRoot $bookkeepingFile) -Force -ErrorAction SilentlyContinue
    if ($item) { Assert-HubEntry $item $writeRights $false }
}
$lock = [IO.File]::Open((Join-Path $controlRoot 'install.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
$stage = $null
$pin = $null
$databasePin = $null
$previousDatabasePin = $null
$previousDatabaseDir = $null
$databaseDir = $null
$copiedPair = $null
$bootDirectory = $null
$backup = $null
$published = $false
$filesChanged = [Collections.Generic.List[object]]::new()
$runtimeFiles = @('agenttether.db','agenttether.db-wal','agenttether.db-shm','agenttether.db-journal','admin-tls\authority.pem','admin-tls\root.crt')
$changedTask = $false
$registered = $false
$healthy = $false
$wasRunning = $false
$oldXml = $null
$updaterDir = $null
$oldUpdaterXml = $null
$changedUpdater = $false
$import = $null
$legacyLock = $null
$publicPortSpecified = $PSBoundParameters.ContainsKey('PublicPort')
$portableSettings = @('AGENTTETHER_COMPUTER_FOLDERS', 'AGENTTETHER_EXPO_PUSH', 'AGENTTETHER_EXPO_PUSH_ACCESS_TOKEN',
    'AGENTTETHER_WEB_PUSH_PUBLIC', 'AGENTTETHER_WEB_PUSH_PRIVATE', 'AGENTTETHER_WEB_PUSH_CONTACT',
    'AGENTTETHER_HARMONY_RELEASE_DIR')
try {
    $locationFile = Join-Path $controlRoot 'install-location.env'
    $previousRoot = $controlRoot
    if (Test-Path -LiteralPath $locationFile) {
        $previousRoot = (Read-Settings $locationFile)['INSTALL_ROOT']
        if (-not $previousRoot) { throw 'Invalid saved installation location.' }
    }
    $previousState = Join-Path $previousRoot 'Hub'
    if ($ChooseDirectory -and -not $InstallDir) {
        $InstallDir = Read-Host "Primary Hub installation directory [Enter for $previousRoot]"
    }
    $root = $previousRoot
    if ($InstallDir) {
        $root = $InstallDir.TrimEnd('\')
        if ($root -ne $controlRoot) {
            if ($root.StartsWith("$previousState\", [StringComparison]::OrdinalIgnoreCase) -or
                $root -eq $previousState -or $root.StartsWith("$LegacyStateDirectory\", [StringComparison]::OrdinalIgnoreCase)) {
                throw 'Choose a location outside the existing Hub state.'
            }
        }
    }
    $state = Join-Path $root 'Hub'
    $binary = Join-Path $state 'agenttether-hub.exe'
    $settingsPath = Join-Path $state 'hub.env'
    Set-PrimaryUpdateStep 'check_task'
    $task = if ($UpdaterExpectedVersion) {
        Get-ScheduledTask -TaskPath '\' -TaskName $taskName -ErrorAction Stop
    } else {
        Get-ScheduledTask | Where-Object { $_.TaskPath -eq '\' -and $_.TaskName -eq $taskName }
    }
    $current = $null
    $taskPin = $null
    if ($task) {
        $current = Get-InstalledHubDirectory $task
        $taskPin = Get-PinnedHubDirectory $task.Actions[0]
        $oldXml = Export-ScheduledTask -TaskName $taskName -TaskPath '\'
        $wasRunning = $task.State -eq 'Running'
        if (-not [IO.File]::Exists((Join-Path $current 'hub.env'))) {
            throw 'The registered Hub has no settings at its expected location. Restore the previous installation.'
        }
    } elseif ([IO.File]::Exists((Join-Path $previousState 'hub.env'))) {
        $current = $previousState
    } elseif (Test-Path -LiteralPath $locationFile) {
        throw "Restore the recorded installation at $previousState before upgrading."
    } elseif ([IO.Directory]::Exists($LegacyStateDirectory)) {
        $current = $LegacyStateDirectory
    } elseif (Get-ChildItem -LiteralPath $previousRoot -Directory -Filter 'previous-*') {
        throw "A previous Hub backup exists under $root. Restore it before creating a new identity."
    }
    $runBinary = $binary
    $runDirectory = $state
    $runArguments = '--env-file "{0}"' -f $settingsPath
    $scratch = $root
    Set-PrimaryUpdateStep 'check_storage'
    if ($KeepExistingPath -or ($taskPin -and $current -eq $state)) {
        if (-not $task -or $current -ne $state -or $FromDockerContainer) {
            throw 'KeepExistingPath requires an existing native Hub at the requested location.'
        }
        if ($state -notmatch '^[A-Za-z]:\\[^"\r\n]+$') { throw 'Invalid pinned Hub path.' }
        Set-PrimaryUpdateStep 'check_volume'
        Assert-MountedNtfsVolume ([IO.Path]::GetPathRoot($state).TrimEnd('\'))
        Set-PrimaryUpdateStep 'pin_directory'
        $pin = Start-HubPin $source $state
        Set-PrimaryUpdateStep 'check_identity'
        if ($taskPin -and -not ([string] $task.Actions[0].Arguments).EndsWith((' "{0}"' -f $pin.Identity))) {
            throw 'The Hub directory identity changed since the existing SYSTEM task was installed.'
        }
        Set-PrimaryUpdateStep 'prepare_boot'
        $scratch = $state
        $bootDirectory = Join-Path $controlRoot ('boot-' + [Guid]::NewGuid().ToString('N'))
        [void][IO.Directory]::CreateDirectory($bootDirectory)
        Assert-HubLocation $bootDirectory $false
        $runBinary = Join-Path $bootDirectory 'agenttether-hub.exe'
        Copy-HubFile $source $runBinary
        Assert-HubEntry (Get-Item -LiteralPath $runBinary) $writeRights $false
        $runDirectory = $bootDirectory
        $runArguments = '--boot-native-hub "{0}" "{1}"' -f $state, $pin.Identity
    } else {
        Set-PrimaryUpdateStep 'check_tree'
        Initialize-HubLocation $root
        if ([IO.Directory]::Exists($state)) {
            Assert-HubLocation $state $true
            if ($current -ne $state -and @(Get-ChildItem -LiteralPath $state -Force).Count) {
                throw "Another installation exists at $state."
            }
            Assert-HubTree $state
        }
    }
    Set-PrimaryUpdateStep 'check_binary'
    $stage = Join-Path $scratch ('install-' + [Guid]::NewGuid().ToString('N'))
    if ($UpgradeOnly) {
        if (-not $task -or -not $current -or $FromDockerContainer) {
            throw 'UpgradeOnly requires an existing registered Windows primary Hub.'
        }
        & $source --supports-online-hub-pairing
        if ($LASTEXITCODE -ne 0) { throw 'The upgrade package does not support online Hub pairing.' }
    }
    if ($UpdaterExpectedVersion) {
        if (-not $wasRunning -or $current -ne $state) {
            throw 'Automatic upgrades require a healthy native Hub at its recorded location.'
        }
        $candidate = (& $source --version | Out-String).Trim()
        if ($LASTEXITCODE -ne 0 -or $candidate -cne $UpdaterExpectedVersion) {
            throw 'The installer does not contain the signed Hub version.'
        }
    }
    if ($FromDockerContainer) {
        if ($current) { throw 'A native installation already exists. Check its identity before importing Docker data.' }
        $import = Join-Path $root ('docker-' + [Guid]::NewGuid().ToString('N'))
        Import-StoppedPrimary $FromDockerContainer $import
        $current = $import
    }
    if ($current -and $current -ne $state -and -not $import) {
        $legacyLock = [IO.File]::Open((Join-Path $current 'install.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
    }
    $saved = @{}
    if ($current) { $saved = Read-Settings (Join-Path $current 'hub.env') }
    $pairKey = $saved['AGENTTETHER_CLUSTER_KEY']
    $adminToken = $saved['AGENTTETHER_ADMIN_TOKEN']
    $previousUrl = $saved['AGENTTETHER_CLUSTER_PRIMARY_HUB_URL']
    $database = Join-Path $state 'agenttether.db'
    $initializing = -not $current
    if ($current) {
        $initializing = [IO.File]::Exists((Join-Path $current 'first-start.pending'))
        $previousDB = Join-Path $current 'agenttether.db'
        if ($saved['AGENTTETHER_PRIMARY_DB_PIN']) {
            $previousDB = $saved['AGENTTETHER_DB']
            $previousDatabaseDir = Get-ManagedDatabaseDirectory $previousDB $controlRoot
            Assert-HubLocation $previousDatabaseDir $true
        }
        if ((-not $initializing -and (-not [IO.File]::Exists($previousDB) -or -not [IO.File]::Exists((Join-Path $current 'admin-tls\authority.pem')))) -or
            $pairKey -cnotmatch '^[A-Za-z0-9_-]{43}$' -or -not $adminToken) {
            throw "Existing Hub state is incomplete at $current. Restore the original files before upgrading."
        }
        if (($saved['AGENTTETHER_DB'] -and [IO.Path]::GetFullPath($saved['AGENTTETHER_DB']) -ne $previousDB) -or
            ($saved['AGENTTETHER_LOCAL_ADMIN_TLS_DIR'] -and [IO.Path]::GetFullPath($saved['AGENTTETHER_LOCAL_ADMIN_TLS_DIR']) -ne (Join-Path $current 'admin-tls'))) {
            throw 'The existing Hub uses a custom database or CA directory. Inspect the original files before upgrading.'
        }
    }
    if ($DatabaseOnSystemDrive -or $previousDatabaseDir) {
        if (-not $task -or $initializing -or $FromDockerContainer -or ($DatabaseOnSystemDrive -and $current -ne $state)) {
            throw 'Database migration requires an existing native primary Hub at its recorded installation.'
        }
        $volume = [IO.Path]::GetPathRoot($controlRoot)
        if ($volume -ne [IO.Path]::GetPathRoot([Environment]::SystemDirectory)) {
            throw 'The protected Hub control directory is not on the system drive.'
        }
        Assert-MountedNtfsVolume $volume.TrimEnd('\')
        $bytes = 0L
        foreach ($suffix in @('', '-wal', '-journal')) {
            $file = [IO.FileInfo]::new($previousDB + $suffix)
            if ($file.Exists) { $bytes += $file.Length }
        }
        if ([IO.DriveInfo]::new($volume).AvailableFreeSpace -lt (2 * $bytes + 128MB)) {
            throw 'The system drive needs enough room for the database copy and journal recovery.'
        }
        # Each upgrade gets a fresh private directory. Replacing hub.env
        # selects the new copy; restoring it selects the untouched old copy.
        $databaseDir = Join-Path $controlRoot ('database-' + [Guid]::NewGuid().ToString('N'))
        New-PrivateHubDirectory $databaseDir
        $databasePin = Start-HubPin $source $databaseDir
        $database = Join-Path $databaseDir 'agenttether.db'
        $runtimeFiles = @('admin-tls\authority.pem','admin-tls\root.crt')
    }
    if ($saved.Count -gt 0) {
        $previousStandbyWeb = $saved['AGENTTETHER_CLUSTER_STANDBY_WEB_URL']
        if (-not $previousStandbyWeb) { $previousStandbyWeb = $saved['AGENTTETHER_CLUSTER_STANDBY_HUB_URL'] }
        if ($saved['AGENTTETHER_CLUSTER_HUB_IDENTITY'] -ne $identity -or $previousStandbyWeb -ne $standbyWeb -or
            [string] $saved['AGENTTETHER_CLUSTER_STANDBY_HUB_URL'] -ne [string] $standbyUrl) {
            throw 'Use the same standby Hub as this installation.'
        }
        $previous = [Uri] $previousUrl
        if (-not $Domain) { $Domain = $previous.Host }
        if (-not $PSBoundParameters.ContainsKey('PublicPort')) { $PublicPort = $previous.Port }
        if ($Domain -ne $previous.Host -or $PublicPort -ne $previous.Port) {
            throw 'Use the original public domain and port for this installation.'
        }
        if ($saved['AGENTTETHER_PUBLIC_URL'] -and -not $PSBoundParameters.ContainsKey('AdminPort')) {
            $AdminPort = ([Uri] $saved['AGENTTETHER_PUBLIC_URL']).Port
        }
        if ($saved['AGENTTETHER_MOBILE_WEB_LISTEN'] -and -not $PSBoundParameters.ContainsKey('ProxyPort')) {
            $ProxyPort = ([Uri] ("http://" + $saved['AGENTTETHER_MOBILE_WEB_LISTEN'])).Port
        }
    }
    if (-not $Domain) { $Domain = Read-Host 'Primary Hub public domain (hostname only)' }
    $Domain = $Domain.Trim().ToLowerInvariant()
    if ($Domain.Length -gt 253 -or $Domain -notmatch '\A(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\z' -or
        $Domain -notmatch '[a-z]') {
        throw 'Use a public DNS name for the primary Hub.'
    }
    if ($AdminPort -eq $ProxyPort) {
        throw 'Choose distinct ports for the two local Hub listeners.'
    }
    $adminUrl = "https://localhost:$AdminPort"
    if ($AdminPort -eq 443) { $adminUrl = 'https://localhost' }
    $proxyAddress = "127.0.0.1:$ProxyPort"
    $primaryUrl = "https://${Domain}:$PublicPort"
    if ($PublicPort -eq 443) { $primaryUrl = "https://$Domain" }
    if ($primaryUrl -in @($identity, $standbyUrl, $standbyWeb)) {
        throw 'Choose an HTTPS address for the primary Hub that is distinct from the standby.'
    }
    if (-not $pairKey) { $pairKey = New-HubToken $source }
    if (-not $adminToken) { $adminToken = New-HubToken $source }

    $pair = [ordered] @{
        AGENTTETHER_CLUSTER_ROLE = 'primary'
        AGENTTETHER_CLUSTER_KEY = $pairKey
        AGENTTETHER_CLUSTER_HUB_IDENTITY = $identity
        AGENTTETHER_CLUSTER_PRIMARY_HUB_URL = $primaryUrl
        AGENTTETHER_CLUSTER_STANDBY_HUB_URL = $standbyUrl
    }
    if ($standbyWeb -ne $standbyUrl) { $pair['AGENTTETHER_CLUSTER_STANDBY_WEB_URL'] = $standbyWeb }
    $lan = $standby['AGENTTETHER_WORKER_LAN_URL']
    $certificate = $standby['AGENTTETHER_WORKER_INVITE_CERT_BASE64']
    if ($lan) { $pair['AGENTTETHER_CLUSTER_STANDBY_LAN_URL'] = $lan }
    if ($certificate) { $pair['AGENTTETHER_CLUSTER_STANDBY_CERT_BASE64'] = $certificate }

    Set-PrimaryUpdateStep 'stage_assets'
    $web = Join-Path $state 'web'
    $adminTls = Join-Path $state 'admin-tls'
    [void][IO.Directory]::CreateDirectory($stage)
    Assert-HubStaging $stage
    Copy-Item -LiteralPath $source -Destination (Join-Path $stage 'agenttether-hub.exe')
    Copy-Item -LiteralPath (Join-Path $assets 'web') -Destination $stage -Recurse
    Set-PrimaryUpdateStep 'check_downloads'
    Copy-Item -LiteralPath (Join-Path $assets 'AgentTether-Windows-x64.zip') -Destination $stage
    $local = [ordered] @{
        AGENTTETHER_PUBLIC_URL = $adminUrl
        AGENTTETHER_LISTEN = "127.0.0.1:$AdminPort"
        AGENTTETHER_MOBILE_WEB_URL = $primaryUrl
        AGENTTETHER_MOBILE_WEB_LISTEN = $proxyAddress
        AGENTTETHER_WORKER_TUNNEL_URL = $primaryUrl
        AGENTTETHER_ADMIN_TOKEN = $adminToken
        AGENTTETHER_LOCAL_ADMIN_TLS_DIR = $adminTls
        AGENTTETHER_DB = $database
        AGENTTETHER_WEB_DIR = $web
        AGENTTETHER_LOG_FILE = Join-Path $state 'hub.log'
        AGENTTETHER_WINDOWS_WORKER_ZIP = Join-Path $state 'AgentTether-Windows-x64.zip'
    }
    if ($databasePin) { $local['AGENTTETHER_PRIMARY_DB_PIN'] = $databasePin.Identity }
    foreach ($name in $portableSettings) { if ($saved[$name]) { $local[$name] = $saved[$name] } }
    foreach ($key in $pair.Keys) { $local[$key] = $pair[$key] }
    Write-Settings (Join-Path $stage 'hub.env') $local
    if ($initializing) { [IO.File]::WriteAllText((Join-Path $stage 'first-start.pending'), '') }
    $tokenPath = Join-Path $state 'admin-token'
    [IO.File]::WriteAllText((Join-Path $stage 'admin-token'), $adminToken)

    if ($UpdaterExpectedVersion) {
        Set-PrimaryUpdateStep 'check_running'
        $running = $null
        $probeDeadline = [DateTime]::UtcNow.AddSeconds(75)
        do {
            try {
                $running = Invoke-RestMethod -Uri "http://$proxyAddress/v1/app/hub-pair/status" -UseBasicParsing -TimeoutSec 8
                break
            } catch {
                if ([DateTime]::UtcNow -ge $probeDeadline) { throw }
                Start-Sleep -Milliseconds 400
            }
        } while ($true)
        if ($running.version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+$' -or
            [Version]$running.version -ge [Version]$UpdaterExpectedVersion) {
            throw 'Automatic upgrades must advance the running Hub version.'
        }
    }
    $oldAddresses = @($saved['AGENTTETHER_LISTEN'], $saved['AGENTTETHER_MOBILE_WEB_LISTEN'])
    foreach ($port in @($ProxyPort, $AdminPort)) {
        if (-not $wasRunning -or "127.0.0.1:$port" -notin $oldAddresses) { Assert-PortAvailable $port }
    }
    Set-PrimaryUpdateStep 'stop_service'
    if ($task) {
        Disable-ScheduledTask -TaskName $taskName -TaskPath '\' | Out-Null
        $changedTask = $true
        if ($wasRunning -or $task.State -eq 'Queued') { Stop-ScheduledTask -TaskName $taskName -TaskPath '\' }
    }
    if ($current) {
        $oldBinary = if ($taskPin) { ([string] $task.Actions[0].Execute).Trim('"') } else { Join-Path $current 'agenttether-hub.exe' }
        Wait-HubStopped $oldBinary
    }
    foreach ($port in @($ProxyPort, $AdminPort)) { Assert-PortAvailable $port }
    if ($current) {
        Set-PrimaryUpdateStep 'backup_database'
        if ($databasePin) {
            if ($previousDatabaseDir) {
                $previousDatabasePin = Start-HubPin $source $previousDatabaseDir
                if ($previousDatabasePin.Identity -cne $saved['AGENTTETHER_PRIMARY_DB_PIN']) {
                    throw 'The managed primary database directory identity has changed.'
                }
            }
            $copiedPair = & $source --copy-primary-database $previousDB $database
            if ($LASTEXITCODE -ne 0 -or -not $copiedPair -or ($UpdaterExpectedVersion -and $copiedPair -cne $running.id)) {
                throw 'Primary database copy, integrity or pair identity check failed.'
            }
            Assert-HubDatabase $database
        }
        # Copy the cold SQLite database and any recovery files together. Executable files
        # and launch scripts from a user's profile must never become the SYSTEM action.
        [void][IO.Directory]::CreateDirectory((Join-Path $stage 'admin-tls'))
        Assert-HubStaging (Join-Path $stage 'admin-tls')
        foreach ($file in $runtimeFiles) {
            $from = Join-Path $current $file
            if ([IO.File]::Exists($from)) { Copy-HubFile $from (Join-Path $stage $file) }
        }
        # An in-place upgrade can keep appending to the original log, including after a rollback.
        $originalLog = Join-Path $current 'hub.log'
        if ($current -ne $state -and [IO.File]::Exists($originalLog)) {
            Copy-HubFile $originalLog (Join-Path $stage 'hub.log')
        }
        if (-not $databasePin -and (-not $initializing -or [IO.File]::Exists((Join-Path $stage 'agenttether.db')))) { Assert-HubDatabase (Join-Path $stage 'agenttether.db') }
        if (-not $initializing -and -not [IO.File]::Exists((Join-Path $stage 'admin-tls\authority.pem'))) { throw 'The original admin CA is missing from the cold copy.' }
    }
    Set-PrimaryUpdateStep 'replace_files'
    if ([IO.Directory]::Exists($state)) {
        # Keep the live directories in place. Windows File.Replace carries the
        # destination file ACL forward and retains the original for rollback.
        $backup = Join-Path $scratch ('previous-' + [Guid]::NewGuid().ToString('N'))
        [void][IO.Directory]::CreateDirectory($backup)
        Assert-HubStaging $backup
        foreach ($file in $runtimeFiles) {
            $live = Join-Path $state $file
            if (-not [IO.File]::Exists($live) -and -not [IO.File]::Exists((Join-Path $stage $file))) {
                # The first startup attempt can create SQLite or TLS files.
                $filesChanged.Add(@{ Live = $live; Previous = $null })
            }
        }
        foreach ($file in [IO.Directory]::GetFiles($stage, '*', 'AllDirectories')) {
            $relative = $file.Substring($stage.Length + 1)
            $live = Join-Path $state $relative
            $parent = Split-Path -Parent $live
            [void][IO.Directory]::CreateDirectory($parent)
            Assert-HubStaging $parent
            $previous = $null
            if ([IO.File]::Exists($live)) {
                $previous = Join-Path $backup $relative
                $backupParent = Split-Path -Parent $previous
                [void][IO.Directory]::CreateDirectory($backupParent)
                Assert-HubStaging $backupParent
            }
            $filesChanged.Add(@{ Live = $live; Previous = $previous })
            if ($previous) {
                [IO.File]::Replace($file, $live, $previous, $false)
            } else {
                Copy-HubFile $file $live
            }
        }
    } else {
        [IO.Directory]::Move($stage, $state)
        $published = $true
    }
    Set-PrimaryUpdateStep 'start_service'
    $action = New-ScheduledTaskAction -Execute $runBinary -Argument $runArguments -WorkingDirectory $runDirectory
    $trigger = New-ScheduledTaskTrigger -AtStartup
    $principal = New-ScheduledTaskPrincipal -UserId 'S-1-5-18' -LogonType ServiceAccount
    $taskOptions = @{
        StartWhenAvailable = $true
        AllowStartIfOnBatteries = $true
        DontStopIfGoingOnBatteries = $true
        DontStopOnIdleEnd = $true
        MultipleInstances = 'IgnoreNew'
        ExecutionTimeLimit = [TimeSpan]::Zero
        RestartInterval = New-TimeSpan -Minutes 1
        RestartCount = 999
    }
    # The live API serves interactive reads. Task Scheduler defaults to 7
    # (below normal), which can starve it when the computer is busy.
    $taskSettings = New-ScheduledTaskSettingsSet @taskOptions -Priority 5
    Register-ScheduledTask -TaskName $taskName -TaskPath '\' -Action $action -Trigger $trigger -Principal $principal -Settings $taskSettings -Force | Out-Null
    $registered = $true
    $changedTask = $true
    Start-ScheduledTask -TaskName $taskName -TaskPath '\'

    Set-PrimaryUpdateStep 'check_startup'
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $probeFailure = 'No healthy response from the local Hub.'
    do {
        try {
            $reported = Invoke-RestMethod -Uri "http://$proxyAddress/v1/workers/identity" -UseBasicParsing -TimeoutSec 2
            $cluster = Invoke-RestMethod -Uri "http://$proxyAddress/v1/app/hub-pair/status" -UseBasicParsing -TimeoutSec 5
            $processIds = @(Get-HubProcessIds $runBinary -SystemSession)
            if ($reported.hub -ceq $identity -and $cluster.node -eq 'home' -and $cluster.id -and
                (-not $copiedPair -or $cluster.id -ceq $copiedPair) -and $processIds.Count -eq 1) {
                # MIB_TCP_STATE_LISTEN is 2. Bound the CIM query as well as the outer probe loop.
                $ports = @(Get-CimInstance -Namespace 'root/StandardCimv2' -ClassName MSFT_NetTCPConnection -OperationTimeoutSec 12 `
                    -Filter "State=2 AND OwningProcess=$($processIds[0]) AND LocalAddress='127.0.0.1'" |
                    Select-Object -ExpandProperty LocalPort)
                $probeFailure = 'The listener ports or running version do not match.'
                $healthy = $AdminPort -in $ports -and $ProxyPort -in $ports -and
                    (-not $UpdaterExpectedVersion -or $cluster.version -ceq $UpdaterExpectedVersion)
            } else {
                $probeFailure = 'The Hub identity or SYSTEM process does not match.'
            }
        } catch {
            $healthy = $false
            $probeFailure = $_.Exception.Message
        }
        if (-not $healthy) { Start-Sleep -Milliseconds 400 }
    } until ($healthy -or $timer.Elapsed.TotalSeconds -ge 180)
    if (-not $healthy) {
        $result = (Get-ScheduledTaskInfo -TaskName $taskName -TaskPath '\').LastTaskResult
        throw "Hub startup checks failed (LastTaskResult=$result). $probeFailure See hub.log in the saved installation."
    }
    Set-PrimaryUpdateStep 'finalizing'
    if (-not $UpdaterExpectedVersion) {
        $updaterSupport = & $source --supports-primary-updater
        if ($updaterSupport -ceq 'yes') {
            $healthy = $false
            $updaterDir = Join-Path $controlRoot ('updater-' + [Guid]::NewGuid().ToString('N'))
            Prepare-HubUpdater $updaterDir
            $oldUpdater = Get-ScheduledTask | Where-Object { $_.TaskName -eq $updaterTaskName -and $_.TaskPath -eq '\' }
            if ($oldUpdater) { $oldUpdaterXml = Export-ScheduledTask -TaskName $updaterTaskName -TaskPath '\' }
            $updaterAction = New-ScheduledTaskAction -Execute (Join-Path $updaterDir 'agenttether-hub.exe') -Argument 'primary-updater' -WorkingDirectory $updaterDir
            $changedUpdater = $true
            if ($oldUpdater -and $oldUpdater.State -in @('Running','Queued')) {
                Stop-ScheduledTask -TaskName $updaterTaskName -TaskPath '\'
            }
            $updaterSettings = New-ScheduledTaskSettingsSet @taskOptions -Priority 7
            Register-ScheduledTask -TaskName $updaterTaskName -TaskPath '\' -Action $updaterAction -Trigger $trigger -Principal $principal -Settings $updaterSettings -Force | Out-Null
            $healthy = $true
        }
    }
    # Commit the active path only after startup verification. Failure still rolls back the task.
    try { Write-Settings $locationFile ([ordered]@{ INSTALL_ROOT = $root }) }
    catch { $healthy = $false; throw }
    [IO.File]::Delete((Join-Path $state 'first-start.pending'))
    if (-not $UpgradeOnly) {
        $output = Join-Path $bundle 'dist'
        New-Item -ItemType Directory -Path $output -Force | Out-Null
        $activation = Join-Path $output 'Dual-Hub-Activation.env'
        Write-Settings $activation $pair
        Write-Host "Private activation file for the standby Hub: $activation"
    }
    Write-Host "Primary Hub HTTPS address: $primaryUrl"
    Write-Host "Reverse proxy target: http://$proxyAddress"
    Write-Host "Private console: $adminUrl"
    Write-Host "Private CA certificate: $(Join-Path $adminTls 'root.crt')"
    Write-Host "Administrator token file: $tokenPath"
    Write-Host "Startup: SYSTEM at boot (session 0). Runtime log: $state\hub.log"
    if ($backup) { Write-Host "Previous cold installation: $backup" }
    elseif ($current -and -not $import) { Write-Host "Previous user installation: $current" }
} catch {
    if (-not $healthy) {
        # Keep exception text local. Only a fixed category and the signed
        # installer's line number can be included in the progress receipt.
        $failedLine = 0
        $category = 'system'
        try {
            $failedLine = [int] $_.InvocationInfo.ScriptLineNumber
            $cause = $_.Exception.GetBaseException()
            $category = if ($cause -is [TimeoutException] -or $cause.Message -match 'timed out') { 'timeout' }
                elseif ($cause -is [UnauthorizedAccessException]) { 'access' }
                elseif ($cause -is [IO.FileNotFoundException] -or $cause -is [IO.DirectoryNotFoundException]) { 'missing' }
                elseif ($cause -is [IO.InvalidDataException]) { 'integrity' }
                elseif ($cause -is [IO.IOException]) { 'io' }
                elseif ($cause -is [System.Management.Automation.RuntimeException]) { 'configuration' }
                else { 'system' }
        } catch { Write-Warning 'Could not classify the failure.' }
        if ($changedTask -or $filesChanged.Count -or $published -or $primaryUpdateStep -eq 'stop_service') {
            Set-PrimaryUpdateStep 'rollback' $primaryUpdateStep $failedLine $category
        } else {
            Set-PrimaryUpdateStep 'preflight_failed' $primaryUpdateStep $failedLine $category
        }
        if ($changedUpdater) {
            if ($oldUpdaterXml) {
                Register-ScheduledTask -TaskName $updaterTaskName -TaskPath '\' -Xml $oldUpdaterXml -Force | Out-Null
                Start-ScheduledTask -TaskName $updaterTaskName -TaskPath '\'
            } elseif (Get-ScheduledTask -TaskName $updaterTaskName -TaskPath '\' -ErrorAction SilentlyContinue) {
                Unregister-ScheduledTask -TaskName $updaterTaskName -TaskPath '\' -Confirm:$false
            }
        }
        if ($registered) {
            Disable-ScheduledTask -TaskName $taskName -TaskPath '\' | Out-Null
            Stop-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction SilentlyContinue
            Wait-HubStopped $runBinary
        }
        if ($published) {
            $failed = Join-Path $root ('failed-' + [Guid]::NewGuid().ToString('N'))
            [IO.Directory]::Move($state, $failed)
            Write-Warning "Saved failed startup files and log at $failed."
        }
        for ($i = $filesChanged.Count - 1; $i -ge 0; $i--) {
            $change = $filesChanged[$i]
            if (-not $change.Previous) {
                [IO.File]::Delete($change.Live)
            } elseif ([IO.File]::Exists($change.Previous)) {
                [IO.File]::Delete($change.Live)
                [IO.File]::Move($change.Previous, $change.Live)
            }
        }
        if ($changedTask) {
            if ($oldXml) {
                Register-ScheduledTask -TaskName $taskName -TaskPath '\' -Xml $oldXml -Force | Out-Null
                if ($wasRunning) { Start-ScheduledTask -TaskName $taskName -TaskPath '\' }
            } else { Unregister-ScheduledTask -TaskName $taskName -TaskPath '\' -Confirm:$false }
        }
    }
    throw
} finally {
    if ($healthy) { Set-PrimaryUpdateStep 'cleanup' }
    if ($legacyLock) { $legacyLock.Dispose() }
    if ($stage -and [IO.Directory]::Exists($stage)) { Remove-Item -LiteralPath $stage -Recurse -Force }
    if ($import -and [IO.Directory]::Exists($import)) { Remove-Item -LiteralPath $import -Recurse -Force }
    foreach ($held in @($previousDatabasePin, $databasePin, $pin)) {
        if ($held) {
            $held.Process.StandardInput.Close()
            if (-not $held.Process.WaitForExit(3000)) { $held.Process.Kill() }
            $held.Process.Dispose()
        }
    }
    # Never delete a database that could have received new requests.
    if ($databasePin -and -not $registered -and -not $healthy -and [IO.Directory]::Exists($databaseDir)) {
        Remove-Item -LiteralPath $databaseDir -Recurse -Force
    }
    if ($bootDirectory -and -not $healthy -and [IO.Directory]::Exists($bootDirectory)) {
        Remove-Item -LiteralPath $bootDirectory -Recurse -Force
    }
    if ($updaterDir -and -not $healthy -and [IO.Directory]::Exists($updaterDir)) {
        Remove-Item -LiteralPath $updaterDir -Recurse -Force
    }
    $lock.Dispose()
    Close-PrimaryUpdateProgress
}
if ($healthy -and $changedUpdater) {
    Start-ScheduledTask -TaskName $updaterTaskName -TaskPath '\'
}
