$ErrorActionPreference = 'Stop'
[Console]::InputEncoding = [Text.UTF8Encoding]::new($false)
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
$request = ConvertFrom-Json -InputObject ([Console]::In.ReadToEnd())
$invoke = [Windows.Automation.InvokePattern]::Pattern
$value = [Windows.Automation.ValuePattern]::Pattern
$selection = [Windows.Automation.SelectionItemPattern]::Pattern
$root = [Windows.Automation.AutomationElement]::RootElement
$descendants = [Windows.Automation.TreeScope]::Descendants
$children = [Windows.Automation.TreeScope]::Children
$rawWalker = [Windows.Automation.TreeWalker]::RawViewWalker
$idProperty = [Windows.Automation.AutomationElement]::AutomationIdProperty
$nameProperty = [Windows.Automation.AutomationElement]::NameProperty
$ariaProperty = [Windows.Automation.AutomationElement]::AriaPropertiesProperty
$typeProperty = [Windows.Automation.AutomationElement]::ControlTypeProperty
$pidProperty = [Windows.Automation.AutomationElement]::ProcessIdProperty
$button = [Windows.Automation.PropertyCondition]::new($typeProperty, [Windows.Automation.ControlType]::Button)
$edit = [Windows.Automation.PropertyCondition]::new($typeProperty, [Windows.Automation.ControlType]::Edit)
$rootDocument = [Windows.Automation.PropertyCondition]::new($idProperty, 'RootWebArea')
$documentType = [Windows.Automation.PropertyCondition]::new($typeProperty, [Windows.Automation.ControlType]::Document)
$textType = [Windows.Automation.PropertyCondition]::new($typeProperty, [Windows.Automation.ControlType]::Text)
$workerSession = (Get-Process -Id $PID).SessionId
$desktopProcesses = 0
$sameSession = 0
$topWindows = 0

function Result([string]$status) {
    ConvertTo-Json -InputObject $status -Compress
}

function CodexDocument {
    foreach ($proc in @(Get-Process -Name ChatGPT,Codex -ErrorAction SilentlyContinue)) {
        $image = $proc.Path
        if (!$image) {
            $image = (Get-CimInstance Win32_Process -Filter ('ProcessId=' + $proc.Id) -ErrorAction SilentlyContinue).ExecutablePath
        }
        if ($image -notmatch '(?i)\\WindowsApps\\OpenAI\.Codex_[^\\]+_2p2nqsd0c76g0\\') { continue }
        $script:desktopProcesses++
        if ($proc.SessionId -ne $workerSession) { continue }
        $script:sameSession++
        $processCondition = [Windows.Automation.PropertyCondition]::new($pidProperty, $proc.Id)
        $windows = @($root.FindAll($children, $processCondition))
        if ($windows.Count -eq 0 -and $proc.MainWindowHandle -ne [IntPtr]::Zero) {
            $windows = @([Windows.Automation.AutomationElement]::FromHandle($proc.MainWindowHandle))
        }
        foreach ($window in $windows) {
            if (!$window) { continue }
            $script:topWindows++
            $document = $window.FindFirst($descendants, $rootDocument)
            if (!$document) {
                [void]$window.FindAll($descendants, [Windows.Automation.Condition]::TrueCondition)
                Start-Sleep -Milliseconds 200
                $document = $window.FindFirst($descendants, $rootDocument)
            }
            if (!$document) {
                $possible = @($window.FindAll($descendants, $documentType) | Where-Object { !$_.Current.IsOffscreen })
                if ($possible.Count -eq 1) { $document = $possible[0] }
            }
            if ($document) { $document }
        }
    }
}

function Workspace([Windows.Automation.AutomationElement]$item) {
    $parent = $rawWalker.GetParent($item)
    while ($parent) {
        if ($parent.Current.ClassName -like '*group/cwd*') { return $parent.Current.Name }
        $parent = $rawWalker.GetParent($parent)
    }
    return ''
}

function TargetButton($document) {
    $named = [Windows.Automation.PropertyCondition]::new($nameProperty, $request.Title)
    foreach ($item in $document.FindAll($descendants, $named)) {
        if ($item.Current.ControlType -eq [Windows.Automation.ControlType]::Button -and
            ((Workspace $item) -ieq $request.Workspace -or $item.Current.ClassName -like '*cursor-interaction*')) { $item }
    }
}

function IsSelected($item) {
    if (($item.Current.ClassName -split '\s+') -contains 'bg-primary-ghost-hover') { return $true }
    if ($ariaProperty -and [string]$item.GetCurrentPropertyValue($ariaProperty) -match '(?:^|;)(?:selected=true|current=page)(?:;|$)') { return $true }
    $pattern = $null
    return ($item.TryGetCurrentPattern($selection, [ref]$pattern) -and $pattern.Current.IsSelected)
}

function HasActiveTitle($document, $composer) {
    $area = $composer.Current.BoundingRectangle
    $named = [Windows.Automation.PropertyCondition]::new($nameProperty, $request.Title)
    foreach ($item in $document.FindAll($descendants, $named)) {
        if ($item.Current.IsOffscreen) { continue }
        $rect = $item.Current.BoundingRectangle
        $sidebar = $item.Current.ClassName -like '*cursor-interaction*' -or (Workspace $item) -ne ''
        if (!$sidebar -and $rect.Width -gt 0 -and $rect.Left -ge ($area.Left - 80) -and $rect.Top -lt $area.Top) {
            return $true
        }
    }
    return $false
}

function HasRecentMessage($document, $composer) {
    if (@($request.Anchors).Count -eq 0) { return $false }
    $area = $composer.Current.BoundingRectangle
    foreach ($item in $document.FindAll($descendants, $textType)) {
        if ($item.Current.IsOffscreen) { continue }
        $rect = $item.Current.BoundingRectangle
        if ($rect.Left -lt ($area.Left - 80) -or $rect.Top -ge $area.Top) { continue }
        $line = $item.Current.Name -replace '\s+', ' '
        foreach ($anchor in $request.Anchors) {
            if ($line.Contains($anchor)) { return $true }
        }
    }
    return $false
}

function IsOriginal($document, $composer) {
    $buttons = @(TargetButton $document)
    if (($buttons.Count -eq 1 -and (IsSelected $buttons[0])) -or (HasActiveTitle $document $composer)) {
        return $true
    }
    return ($buttons.Count -eq 1 -and (HasRecentMessage $document $composer))
}

function ModelKey([string]$name) {
    return ($name.ToLowerInvariant() -replace '[^a-z0-9]', '')
}

function Composer($document) {
    foreach ($item in $document.FindAll($descendants, $edit)) {
        if ($item.Current.IsEnabled -and !$item.Current.IsOffscreen -and
            $item.Current.ClassName -like '*ProseMirror*') { $item }
    }
}

function ModelButton($document, $composer) {
    $frame = $composer.Current.BoundingRectangle
    foreach ($item in $document.FindAll($descendants, $button)) {
        if ($item.Current.IsOffscreen -or !$item.Current.IsEnabled) { continue }
        $area = $item.Current.BoundingRectangle
        if ($area.Bottom -lt ($frame.Top - 30) -or $area.Top -gt ($frame.Bottom + 85)) { continue }
        $name = $item.Current.Name
        if ($modelKeys -contains (ModelKey $name) -or $name -match '^(?i:Model|Model and reasoning|Switch model|模型|切换模型|选择模型)$') { $item }
    }
}

function InvokeButton($item) {
    $pattern = $null
    if (!$item.TryGetCurrentPattern($invoke, [ref]$pattern)) { return $false }
    $pattern.Invoke()
    return $true
}

function FindModelOption($document) {
    foreach ($item in $document.FindAll($descendants, [Windows.Automation.Condition]::TrueCondition)) {
        if (!$item.Current.IsEnabled -or $item.Current.IsOffscreen -or (ModelKey $item.Current.Name) -ne $chosen) { continue }
        if ($item.Current.ControlType -in @([Windows.Automation.ControlType]::MenuItem, [Windows.Automation.ControlType]::RadioButton, [Windows.Automation.ControlType]::ListItem)) { $item }
    }
}

$documents = @(CodexDocument)
if ($request.ProbeOnly) {
    if ($documents.Count -gt 0) { Result 'accessible' }
    elseif ($topWindows -gt 0) { Result 'no-document' }
    elseif ($sameSession -gt 0) { Result 'no-window' }
    elseif ($desktopProcesses -gt 0) { Result 'other-session' }
    else { Result 'no-desktop-process' }
    exit
}
if ($documents.Count -eq 0) { Result 'window'; exit }
$modelKeys = @($request.ModelNames | ForEach-Object { ModelKey $_ })
$chosen = ModelKey $request.Model
$threadId = [Guid]::Empty
if (![Guid]::TryParse($request.ThreadID, [ref]$threadId)) { Result 'thread-link'; exit }
try {
    Start-Process -FilePath ('codex://threads/' + $threadId.ToString())
} catch { Result 'thread-link'; exit }
$navigation = [Diagnostics.Stopwatch]::StartNew()
$triedSidebar = $false
Start-Sleep -Milliseconds 650
do {
    $document = $null
    $composer = $null
    $targets = @()
    try {
        foreach ($candidate in @(CodexDocument)) {
            $editors = @(Composer $candidate)
            if ($editors.Count -ne 1) { continue }
            if (IsOriginal $candidate $editors[0]) {
                if ($document) { Result 'thread-selection'; exit }
                $document = $candidate
                $composer = $editors[0]
            } elseif (!$triedSidebar) {
                $targets += @(TargetButton $candidate)
            }
        }
        if ($document) { break }
        if (!$triedSidebar -and $targets.Count -eq 1 -and $navigation.ElapsedMilliseconds -ge 1600) {
            $triedSidebar = $true
            [void](InvokeButton $targets[0])
        }
    } catch [Windows.Automation.ElementNotAvailableException] {
        $document = $null
    }
    Start-Sleep -Milliseconds 350
} while ($navigation.ElapsedMilliseconds -lt 4500)
if (!$document) { Result 'thread-selection'; exit }
$draft = $null
if (!$composer.TryGetCurrentPattern($value, [ref]$draft) -or $draft.Current.IsReadOnly) { Result 'input'; exit }
if (![string]::IsNullOrWhiteSpace($draft.Current.Value)) { Result 'draft'; exit }
$select = @(ModelButton $document $composer)
if ($select.Count -ne 1) { Result 'model'; exit }
if ((ModelKey $select[0].Current.Name) -ne $chosen) {
    if (!(InvokeButton $select[0])) { Result 'model'; exit }
    Start-Sleep -Milliseconds 250
    $option = @(FindModelOption $document)
    if ($option.Count -ne 1) { Result 'model'; exit }
    if (!(InvokeButton $option[0])) {
        $pattern = $null
        if (!$option[0].TryGetCurrentPattern($selection, [ref]$pattern)) { Result 'model'; exit }
        $pattern.Select()
    }
    Start-Sleep -Milliseconds 250
}
$select = @(ModelButton $document $composer)
if (!(IsOriginal $document $composer)) {
    Result 'thread-selection'; exit
}
if ($select.Count -ne 1 -or (ModelKey $select[0].Current.Name) -ne $chosen) { Result 'model'; exit }
if (![string]::IsNullOrWhiteSpace($draft.Current.Value)) { Result 'draft'; exit }
$draft.SetValue($request.Prompt)
Start-Sleep -Milliseconds 120
$send = @($document.FindAll($descendants, $button) | Where-Object {
    $_.Current.IsEnabled -and !$_.Current.IsOffscreen -and
    $_.Current.Name -in @('发送', '发送消息', 'Send', 'Send message')
})
$sameThread = IsOriginal $document $composer
if ($send.Count -ne 1 -or !$sameThread -or
    $draft.Current.Value.TrimEnd() -cne $request.Prompt.TrimEnd()) {
    if ($draft.Current.Value.TrimEnd() -ceq $request.Prompt.TrimEnd()) { $draft.SetValue('') }
    Result 'input'; exit
}
if (!(InvokeButton $send[0])) {
    if ($draft.Current.Value.TrimEnd() -ceq $request.Prompt.TrimEnd()) { $draft.SetValue('') }
    Result 'input'; exit
}
Result 'sent'
