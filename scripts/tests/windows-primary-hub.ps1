# Run in an elevated, disposable Windows runner with no AgentTether installation.
#Requires -RunAsAdministrator
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
function Check($Condition, [string] $Message) { if (-not $Condition) { throw $Message } }
$repo = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$root = Join-Path $env:ProgramFiles 'AgentTether Primary Hub'
$name = 'AgentTether Primary Hub'
Check (-not (Test-Path $root) -and -not (Test-Path (Join-Path $env:LOCALAPPDATA 'AgentTether\Hub'))) 'Run on an empty test machine.'
Check (-not (Get-ScheduledTask | Where-Object { $_.TaskName -eq $name })) 'Existing primary task found.'
$bundle = Join-Path ([IO.Path]::GetTempPath()) ('AgentTether test ' + [Guid]::NewGuid())
$state = Join-Path $root 'Hub'
$customParent = Join-Path $env:ProgramFiles ('AgentTether test ' + [Guid]::NewGuid())
$customRoot = Join-Path $customParent 'New Hub directory'
$legacy = Join-Path $root 'legacy test\AgentTether\Hub'
$installer = Join-Path $bundle 'scripts\install-primary-hub.ps1'
$exe = Join-Path $bundle 'hub-native\agenttether-hub-windows-amd64.exe'
$systemPS = Join-Path ([Environment]::SystemDirectory) 'WindowsPowerShell\v1.0\powershell.exe'
# Provision fixture ACLs as the machine administrator. The installer may
# read them, and the test will verify that the settings survive the upgrade.
function New-PrivateFixtureDirectory([string] $Path) {
    [void][IO.Directory]::CreateDirectory($Path)
    $acl = [Security.AccessControl.DirectorySecurity]::new()
    $acl.SetAccessRuleProtection($true, $false)
    foreach ($sid in @('S-1-5-18','S-1-5-32-544')) {
        $who = [Security.Principal.SecurityIdentifier]::new($sid)
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($who, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow'))
    }
    $acl.SetOwner([Security.Principal.SecurityIdentifier]::new('S-1-5-32-544'))
    Set-Acl -LiteralPath $Path -AclObject $acl
}

function Install-TestHub {
    & $systemPS -NoProfile -ExecutionPolicy Bypass -File $installer -Domain primary.example.test -LegacyStateDirectory $legacy @args
}
try {
    New-PrivateFixtureDirectory $root
    New-PrivateFixtureDirectory $customParent
    New-Item -ItemType Directory -Path (Join-Path $bundle 'hub-native\web'),(Join-Path $bundle 'scripts') -Force | Out-Null
    Copy-Item (Join-Path $repo 'scripts\install-primary-hub.ps1') $installer
    # A data drive may give Authenticated Users Modify on the volume itself.
    # It must still refuse Delete Child there and Modify on ordinary ancestors.
    $installerAst = [System.Management.Automation.Language.Parser]::ParseFile($installer, [ref]$null, [ref]$null)
    $rightsFunction = $installerAst.Find({
        param($node)
        $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq 'Get-HubDirectoryUnsafeRights'
    }, $false)
    . ([scriptblock]::Create($rightsFunction.Extent.Text))
    $volumeRights = Get-HubDirectoryUnsafeRights $true $false
    $parentRights = Get-HubDirectoryUnsafeRights $false $false
    $modify = [Security.AccessControl.FileSystemRights]::Modify
    $deleteChild = [Security.AccessControl.FileSystemRights]::DeleteSubdirectoriesAndFiles
    Check (-not ($volumeRights -band $modify)) 'Modify on a mounted NTFS volume root should allow a protected child.'
    Check ($volumeRights -band $deleteChild) 'Delete Child on a mounted NTFS volume root must be rejected.'
    Check ($parentRights -band $modify) 'Modify on an ordinary parent must still be rejected.'
    Set-Content (Join-Path $bundle 'hub-native\web\index.html') '<html>Hub</html>' -Encoding ASCII
    Set-Content (Join-Path $bundle 'hub-native\AgentTether-Windows-x64.zip') 'unused test download' -Encoding ASCII
    Set-Content (Join-Path $bundle 'Existing-Hub.env') @(
        'AGENTTETHER_PUBLIC_URL=https://standby-lan.example.test',
        'AGENTTETHER_WORKER_TUNNEL_URL=https://standby-worker.example.test',
        'AGENTTETHER_MOBILE_WEB_URL=https://standby.example.test') -Encoding ASCII
    & go build -o $exe ./cmd/agenttether-hub
    Check ($LASTEXITCODE -eq 0) 'Build failed.'
    Install-TestHub
    Check ($LASTEXITCODE -eq 0) 'Fresh install failed.'
    $pairURL = 'http://127.0.0.1:18081/v1/app/hub-pair/status'
    $id = (Invoke-RestMethod $pairURL).id
    $ca = (Get-FileHash (Join-Path $state 'admin-tls\authority.pem')).Hash
    $tokenHash = (Get-FileHash (Join-Path $state 'admin-token')).Hash
    $activation = (Get-FileHash (Join-Path $bundle 'dist\Dual-Hub-Activation.env')).Hash

    # Keep an authenticated browser session in the original DB across both migrations.
    $cookieJar = Join-Path $bundle 'test-login.cookies'
    $body = @{token=[IO.File]::ReadAllText((Join-Path $state 'admin-token'))} | ConvertTo-Json -Compress
    $body | & curl.exe -ksSf -o NUL -c $cookieJar -H 'Origin: https://localhost:18443' -H 'Content-Type: application/json' --data-binary '@-' https://localhost:18443/v1/app/login
    Check ($LASTEXITCODE -eq 0) 'Fixture login failed.'
    foreach ($wrapper in @($false,$true)) {
        $task = Get-ScheduledTask -TaskName $name
        Check ($task.State -eq 'Running' -and $task.Principal.LogonType -eq 'ServiceAccount') 'Unexpected principal or task state.'
        Check (@($task.Triggers).Count -eq 1 -and $task.Triggers[0].CimClass.CimClassName -eq 'MSFT_TaskBootTrigger') 'Expected a boot trigger.'
        Check ($task.Settings.Priority -eq 5) 'The interactive Hub must use normal priority.'
        Check ($task.Settings.RestartCount -eq 999 -and -not $task.Settings.IdleSettings.StopOnIdleEnd) 'Unexpected recovery settings.'
        $proc = @(Get-CimInstance Win32_Process -Filter "Name='agenttether-hub.exe'" | Where-Object ExecutablePath -eq $task.Actions.Execute)
        Check ($proc.Count -eq 1 -and $proc[0].SessionId -eq 0) 'Hub must run in system session 0.'
        Check ((Get-Process -Id $proc[0].ProcessId).PriorityClass -eq 'Normal') 'Unexpected Hub process priority.'
        Stop-ScheduledTask -TaskName $name
        Wait-Process -Id $proc[0].ProcessId -Timeout 15 -ErrorAction SilentlyContinue
        if (Test-Path $legacy) { Remove-Item -LiteralPath $legacy -Recurse -Force }
        [void][IO.Directory]::CreateDirectory((Split-Path $legacy))
        [IO.Directory]::Move($state,$legacy)
        $settings = Join-Path $legacy 'hub.env'
        $content = [IO.File]::ReadAllText($settings).Replace($state,$legacy)
        [IO.File]::WriteAllText($settings,$content)
        if ($wrapper) {
            Set-Content (Join-Path $legacy 'start-hub.cmd') '@echo off' -Encoding ASCII
            $action = New-ScheduledTaskAction -Execute $env:ComSpec -Argument ('/d /c ""{0}\start-hub.cmd""' -f $legacy) -WorkingDirectory $legacy
        } else {
            $action = New-ScheduledTaskAction -Execute (Join-Path $legacy 'agenttether-hub.exe') -Argument ('--env-file "{0}"' -f $settings) -WorkingDirectory $legacy
        }
        Register-ScheduledTask -TaskName $name -Action $action -Principal $task.Principal -Trigger $task.Triggers -Force | Out-Null
        Install-TestHub
        Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'Legacy migration changed the pair.'
        Check ((Get-FileHash (Join-Path $state 'admin-token')).Hash -eq $tokenHash -and (Get-FileHash (Join-Path $state 'admin-tls\authority.pem')).Hash -eq $ca) 'Original credentials changed.'
    }
    Install-TestHub
    Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'In-place upgrade failed.'
    Install-TestHub -InstallDir $env:ProgramFiles
    Check ($LASTEXITCODE -ne 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'An unrelated directory must be refused.'
    $parentAcl = (Get-Acl -LiteralPath $customParent).Sddl
    Check (-not (Test-Path -LiteralPath $customRoot)) 'The custom installation must start with a missing directory.'
    Install-TestHub -InstallDir $customRoot
    Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'Move to a custom directory failed.'
    Check ((Get-Acl -LiteralPath $customParent).Sddl -ceq $parentAcl) 'Creating a Hub directory changed its parent ACL.'
    $state = Join-Path $customRoot 'Hub'
    $existingFile = Join-Path $state 'hub.env'
    $acl = Get-Acl -LiteralPath $existingFile
    $acl.SetAccessRuleProtection($true, $true)
    Set-Acl -LiteralPath $existingFile -AclObject $acl
    $acl = Get-Acl -LiteralPath $state
    $acl.SetAccessRuleProtection($true, $true)
    Set-Acl -LiteralPath $state -AclObject $acl
    $savedRootAcl = (Get-Acl -LiteralPath $customRoot).Sddl
    $savedStateAcl = (Get-Acl -LiteralPath $state).Sddl
    $sections = [Security.AccessControl.AccessControlSections]::Access
    $savedFileAcl = (Get-Acl -LiteralPath $existingFile).GetSecurityDescriptorSddlForm($sections)
    Install-TestHub
    Check ($LASTEXITCODE -eq 0 -and (Get-ScheduledTask -TaskName $name).Actions.WorkingDirectory -eq $state) 'Upgrade forgot the custom directory.'
    Check ((Get-FileHash (Join-Path $state 'admin-token')).Hash -eq $tokenHash -and (Get-FileHash (Join-Path $state 'admin-tls\authority.pem')).Hash -eq $ca) 'Credentials changed after moving.'
    Check ((Get-Acl -LiteralPath $customRoot).Sddl -ceq $savedRootAcl -and
        (Get-Acl -LiteralPath $state).Sddl -ceq $savedStateAcl -and
        (Get-Acl -LiteralPath $existingFile).GetSecurityDescriptorSddlForm($sections) -ceq $savedFileAcl) 'Upgrade changed provisioned ACLs.'
    $goodExecutable = "$exe.valid"
    Copy-Item -LiteralPath $exe -Destination $goodExecutable
    # A broken replacement must restore the working binary, task and cold database.
    [IO.File]::WriteAllText($exe,'invalid test executable')
    Install-TestHub
    Check ($LASTEXITCODE -ne 0) 'Broken installer unexpectedly succeeded.'
    & curl.exe --retry 10 --retry-connrefused --retry-delay 1 -ksSf -o NUL -b $cookieJar https://localhost:18443/v1/app/me
    Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'Rollback lost the browser session or pair ID.'
    Check ((Get-FileHash (Join-Path $bundle 'dist\Dual-Hub-Activation.env')).Hash -eq $activation) 'Activation identity changed.'
    Check ((Get-Acl -LiteralPath $customRoot).Sddl -ceq $savedRootAcl -and
        (Get-Acl -LiteralPath $state).Sddl -ceq $savedStateAcl -and
        (Get-Acl -LiteralPath $existingFile).GetSecurityDescriptorSddlForm($sections) -ceq $savedFileAcl) 'Rollback changed provisioned ACLs.'
    [IO.File]::Replace($goodExecutable, $exe, [NullString]::Value)
    # This allow rule applies to the shared parent itself and models D:\soft.
    $folderAcl = Get-Acl -LiteralPath $customParent
    $users = [Security.Principal.SecurityIdentifier]::new('S-1-5-11')
    $folderAcl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($users, 'Modify', 'Allow'))
    Set-Acl -LiteralPath $customParent -AclObject $folderAcl
    $sharedParentAcl = (Get-Acl -LiteralPath $customParent).Sddl
    Install-TestHub -UpgradeOnly -KeepExistingPath -InstallDir $customRoot
    Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'Pinned upgrade failed under a shared parent.'
    $pinnedTask = Get-ScheduledTask -TaskName $name
    Check ($pinnedTask.Actions.Execute -like "$root\boot-*\agenttether-hub.exe" -and
        $pinnedTask.Actions.Arguments.StartsWith(('--boot-native-hub "{0}" ' -f $state)) -and
        $pinnedTask.Principal.LogonType -eq 'ServiceAccount' -and
        $pinnedTask.Triggers[0].CimClass.CimClassName -eq 'MSFT_TaskBootTrigger') 'Found an unexpected SYSTEM boot action.'
    Check ((Get-Acl -LiteralPath $customParent).Sddl -ceq $sharedParentAcl -and
        (Get-Acl -LiteralPath $state).Sddl -ceq $savedStateAcl) 'Pinned upgrade changed the original ACL.'
    & $exe --boot-native-hub $state 'ffffffff-ffffffffffffffff'
    Check ($LASTEXITCODE -ne 0) 'A different directory identity was allowed to start.'
    Install-TestHub -UpgradeOnly
    Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'Pinned installation could not upgrade in place again.'
    & curl.exe --retry 10 --retry-connrefused --retry-delay 1 -ksSf -o NUL -b $cookieJar https://localhost:18443/v1/app/me
    Check ($LASTEXITCODE -eq 0) 'Pinned upgrade stopped serving the original browser session.'

    # Fail after replacing the settings and starting the new task. Restoring the
    # original hub.env must point back to the original database under $state.
    $beforeMigration = (Get-FileHash $existingFile).Hash
    $installerBytes = [IO.File]::ReadAllBytes($installer)
    try {
        $text = [IO.File]::ReadAllText($installer)
        $startup = "Set-PrimaryUpdateStep 'check_startup'"
        Check ($text.Contains($startup)) 'Could not find the startup check.'
        [IO.File]::WriteAllText($installer, $text.Replace($startup, "throw 'Deliberate startup failure in the disposable test'"))
        Install-TestHub -UpgradeOnly -DatabaseOnSystemDrive
        Check ($LASTEXITCODE -ne 0) 'The simulated database migration failure did not roll back.'
    } finally {
        [IO.File]::WriteAllBytes($installer, $installerBytes)
    }
    & curl.exe --retry 10 --retry-connrefused --retry-delay 1 -ksSf -o NUL -b $cookieJar https://localhost:18443/v1/app/me
    Check ($LASTEXITCODE -eq 0 -and (Get-FileHash $existingFile).Hash -ceq $beforeMigration -and
        (Invoke-RestMethod $pairURL).id -ceq $id) 'Migration rollback lost the original settings or session.'
    function Get-TestDatabase {
        $line = Get-Content -LiteralPath $existingFile | Where-Object { $_.StartsWith('AGENTTETHER_DB=') }
        $path = $line.Substring('AGENTTETHER_DB='.Length)
        $folder = [IO.Path]::GetDirectoryName($path)
        Check ([IO.Path]::GetDirectoryName($folder) -eq $root -and
            [IO.Path]::GetFileName($folder) -cmatch '^database-[a-f0-9]{32}$' -and
            $path -eq (Join-Path $folder 'agenttether.db') -and [IO.File]::Exists($path)) 'Unexpected managed database location.'
        Check ([bool](Select-String -LiteralPath $existingFile -Pattern '^AGENTTETHER_PRIMARY_DB_PIN=[a-f0-9]{8}-[a-f0-9]{16}$')) 'Missing database identity.'
        Check ((Get-ScheduledTask -TaskName $name).Actions.Arguments.StartsWith(('--boot-native-hub "{0}" ' -f $state))) 'Migration moved the installed application.'
        return $path
    }
    Install-TestHub -UpgradeOnly -DatabaseOnSystemDrive
    Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'Moving the database changed the pair.'
    $firstManaged = Get-TestDatabase
    $original = Join-Path $state 'agenttether.db'
    $originalHash = (Get-FileHash $original).Hash
    Install-TestHub -UpgradeOnly
    Check ($LASTEXITCODE -eq 0 -and (Invoke-RestMethod $pairURL).id -ceq $id) 'Follow-up upgrade changed the pair.'
    $secondManaged = Get-TestDatabase
    Check ($firstManaged -ne $secondManaged -and [IO.File]::Exists($firstManaged) -and
        (Get-FileHash $original).Hash -ceq $originalHash) 'Follow-up upgrade lost or changed a cold database.'
    & curl.exe --retry 10 --retry-connrefused --retry-delay 1 -ksSf -o NUL -b $cookieJar https://localhost:18443/v1/app/me
    Check ($LASTEXITCODE -eq 0) 'Moving the database invalidated the existing browser session.'
} finally {
    $owned = Get-ScheduledTask | Where-Object { $_.TaskName -eq $name -and $_.TaskPath -eq '\' }
    if ($owned) {
        Disable-ScheduledTask -TaskName $name | Out-Null
        Stop-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue
        Unregister-ScheduledTask -TaskName $name -Confirm:$false
    }
    if (Test-Path $root) {
        Get-CimInstance Win32_Process -Filter "Name='agenttether-hub.exe'" | Where-Object { $_.ExecutablePath -like "$root\*" } |
            ForEach-Object { Wait-Process -Id $_.ProcessId -Timeout 15 -ErrorAction SilentlyContinue }
        Remove-Item -LiteralPath $root -Recurse -Force
    }
    if (Test-Path $customParent) { Remove-Item -LiteralPath $customParent -Recurse -Force }
    if (Test-Path $bundle) { Remove-Item -LiteralPath $bundle -Recurse -Force }
}
