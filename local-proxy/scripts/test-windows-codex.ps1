#Requires -Version 5.1
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$ProxyPath,

    [string]$SessionId,
    [string]$CodexPath
)

# The proxy omits optional JSON properties.
Set-StrictMode -Version 1.0
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Net.Http

function Resolve-ExecutablePath {
    param([string]$Path)
    $file = Get-Item -LiteralPath $Path
    if ($file -isnot [System.IO.FileInfo]) {
        throw "Expected an executable file at '$Path'."
    }
    $file.FullName
}

function Invoke-ProxyCommand {
    param([string]$Command, [string[]]$Arguments)
    $lines = & $proxyExe $Command @codexArguments @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "CLI $Command failed with exit code $LASTEXITCODE."
    }
    $lines -join [Environment]::NewLine
}

function Find-ListedSession {
    param($Page, [scriptblock]$ReadPage, [string]$Transport)
    $seenCursors = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    while ($true) {
        foreach ($entry in $Page.sessions) {
            if ($entry.id -ceq $SessionId) { return $entry }
        }
        $cursor = [string]$Page.nextCursor
        if ([string]::IsNullOrEmpty($cursor)) {
            throw "$Transport list: session '$SessionId' was not listed."
        }
        if (-not $seenCursors.Add($cursor)) {
            throw "$Transport list returned the same cursor twice."
        }
        $Page = & $ReadPage $cursor
    }
}

function Assert-SessionHistory {
    param($History, [string]$Phase, [string]$ExistingTurnId)
    if ($History.sessionId -cne $SessionId -or @($History.turns | Where-Object { $null -ne $_ }).Count -eq 0) {
        throw "$Phase did not return turns for session '$SessionId'."
    }
    if ($ExistingTurnId -and $ExistingTurnId -cnotin $History.turns.id) {
        throw "$Phase did not retain the starting history turn '$ExistingTurnId'."
    }
}

function Assert-CompletedTurn {
    param([object[]]$Events, [string]$Phase, [string]$PreviousTurnId)
    if ($Events.Count -eq 0 -or $Events[0].type -cne 'turn.accepted' -or
        $Events[0].sessionId -cne $SessionId -or -not $Events[0].turnId) {
        throw "$Phase did not begin a turn for session '$SessionId'."
    }
    $terminal = @($Events | Where-Object { $_.method -ceq 'turn/completed' -or $_.type -ceq 'turn.error' })
    $last = $Events[-1]
    $turnId = $Events[0].turnId
    if ($turnId -ceq $PreviousTurnId) {
        throw "$Phase reused the previous turn '$turnId'."
    }
    if ($terminal.Count -ne 1 -or $last.method -cne 'turn/completed' -or
        $last.params.threadId -cne $SessionId -or $last.params.turn.id -cne $turnId -or
        $last.params.turn.status -cne 'completed') {
        throw "$Phase did not end with a successful turn/completed for the original session."
    }
    foreach ($event in $Events) {
        if ($event.params.threadId -cne $SessionId -or $event.params.turnId -cne $turnId) { continue }
        if ($event.method -ceq 'item/agentMessage/delta' -and $event.params.delta) { return }
        if ($event.method -ceq 'item/completed' -and $event.params.item.type -ceq 'agentMessage' -and
            $event.params.item.text) { return }
    }
    throw "$Phase completed without an assistant reply event for the original turn."
}

function Assert-MessageWrittenBack {
    param($History, [string]$Text, [string]$Phase, [string]$TurnId)
    $matchingTurns = @($History.turns | Where-Object { $_.id -ceq $TurnId })
    if (-not $TurnId -or $matchingTurns.Count -ne 1 -or $matchingTurns[0].status -cne 'completed') {
        throw "$Phase did not find exactly one completed turn '$TurnId' in history."
    }
    $copies = 0
    $answered = $false
    foreach ($turn in $History.turns) {
        foreach ($item in $turn.items) {
            if ($item.type -ceq 'userMessage') {
                foreach ($block in $item.content) {
                    if ($block.type -cne 'text' -or $block.text -cne $Text) { continue }
                    if ($turn.id -cne $TurnId) { throw "$Phase found the test message in a different turn." }
                    $copies++
                }
            } elseif ($turn.id -ceq $TurnId -and $copies -eq 1 -and $item.type -ceq 'agentMessage' -and
                -not [string]::IsNullOrWhiteSpace($item.text)) {
                $answered = $true
            }
        }
    }
    if ($copies -ne 1 -or -not $answered) {
        throw "$Phase expected one test message followed by a reply in turn '$TurnId'."
    }
}

function Invoke-HttpJson {
    param([string]$Path)
    $response = $http.GetAsync($Path).GetAwaiter().GetResult()
    try {
        if ([int]$response.StatusCode -ne 200) {
            throw "GET $Path returned HTTP $([int]$response.StatusCode)."
        }
        ConvertFrom-Json -InputObject ($response.Content.ReadAsStringAsync().GetAwaiter().GetResult())
    }
    finally {
        $response.Dispose()
    }
}

function Invoke-HttpTurn {
    param([string]$Path, [string]$Text)
    $request = [System.Net.Http.HttpRequestMessage]::new([System.Net.Http.HttpMethod]::Post, $Path)
    $response = $null
    $reader = $null
    try {
        $body = @{ text = $Text } | ConvertTo-Json -Compress
        $request.Content = [System.Net.Http.StringContent]::new($body, [Text.Encoding]::UTF8, 'application/json')
        $watch = [Diagnostics.Stopwatch]::StartNew()
        $response = $http.SendAsync($request, [System.Net.Http.HttpCompletionOption]::ResponseHeadersRead).GetAwaiter().GetResult()
        if ([int]$response.StatusCode -ne 200 -or $response.Content.Headers.ContentType.MediaType -ne 'application/x-ndjson') {
            throw "HTTP send expected HTTP 200 and NDJSON, got HTTP $([int]$response.StatusCode) and '$($response.Content.Headers.ContentType)'."
        }
        $reader = [IO.StreamReader]::new($response.Content.ReadAsStreamAsync().GetAwaiter().GetResult(), [Text.Encoding]::UTF8)
        while ($true) {
            $lineTask = $reader.ReadLineAsync()
            $remaining = [int][Math]::Max(0, ($http.Timeout.TotalMilliseconds - $watch.ElapsedMilliseconds))
            if (-not $lineTask.Wait($remaining)) { throw 'HTTP send timed out while reading the event stream.' }
            $line = $lineTask.GetAwaiter().GetResult()
            if ($null -eq $line) { break }
            if ($line) { ConvertFrom-Json -InputObject $line }
        }
    }
    finally {
        if ($null -ne $reader) { $reader.Dispose() }
        if ($null -ne $response) { $response.Dispose() }
        $request.Dispose()
    }
}

$proxyExe = Resolve-ExecutablePath $ProxyPath
$codexArguments = @()
$serverArguments = 'serve -listen 127.0.0.1:0'
if ($CodexPath) {
    $codexExe = Resolve-ExecutablePath $CodexPath
    $codexArguments = @('-codex', $codexExe)
    $serverArguments += (' -codex "{0}"' -f $codexExe)
}

$server = $null
$http = $null
$originalEncoding = [Console]::OutputEncoding
try {
    [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
    $readCliPage = {
        param([string]$Cursor)
        $pageArgs = @('-limit', '25')
        if ($Cursor) { $pageArgs += @('-cursor', $Cursor) }
        ConvertFrom-Json -InputObject (Invoke-ProxyCommand 'list' $pageArgs)
    }
    $firstPage = & $readCliPage ''
    if (-not $SessionId) {
        if (-not $firstPage.sessions) { throw 'CLI list returned no existing sessions.' }
        $firstPage.sessions | Format-Table id, title, cwd -AutoSize | Out-Host
        $SessionId = Read-Host 'ID of an existing test session (two turns will be appended)'
    }
    $SessionId = $SessionId.Trim()
    if (-not $SessionId) { throw 'A session ID is required.' }

    $session = Find-ListedSession $firstPage $readCliPage 'CLI'
    Write-Host "PASS CLI list ($($session.id))"
    $before = ConvertFrom-Json -InputObject (Invoke-ProxyCommand 'history' @($SessionId))
    Assert-SessionHistory $before 'CLI history'
    $existingTurnId = [string]$before.turns[0].id
    if (-not $existingTurnId) { throw 'CLI history did not include an ID for the latest existing turn.' }
    Write-Host 'PASS CLI history'

    $token = [Guid]::NewGuid().ToString('N')
    $startInfo = [Diagnostics.ProcessStartInfo]::new($proxyExe, $serverArguments)
    $startInfo.UseShellExecute = $false
    $startInfo.WorkingDirectory = (Get-Location -PSProvider FileSystem).ProviderPath
    $startInfo.RedirectStandardError = $true
    $startInfo.EnvironmentVariables['SESSIONHUB_TOKEN'] = $token
    $startInfo.EnvironmentVariables['SESSIONHUB_MAIL_CONFIG'] = 'off'
    $server = [Diagnostics.Process]::Start($startInfo)
    $listeningTask = $server.StandardError.ReadLineAsync()
    if (-not $listeningTask.Wait(10000)) { throw 'SessionHub HTTP startup timed out.' }
    $startup = $listeningTask.GetAwaiter().GetResult()
    if ($startup -notmatch '^SessionHub listening at (http://127\.0\.0\.1:\d+)$') {
        throw "SessionHub HTTP server did not start: $startup"
    }
    $baseUri = [Uri]$Matches[1]
    [void]$server.StandardError.ReadToEndAsync()

    $handler = [System.Net.Http.HttpClientHandler]::new()
    $handler.UseProxy = $false
    $http = [System.Net.Http.HttpClient]::new($handler)
    $http.BaseAddress = $baseUri
    $http.Timeout = [TimeSpan]::FromSeconds(330)
    $sessionsPath = '/api/v1/sessions'
    $sessionPath = "$sessionsPath/$([Uri]::EscapeDataString($SessionId))"
    $historyPath = "$sessionPath/history"
    $unauthenticated = $http.GetAsync($sessionsPath).GetAwaiter().GetResult()
    try {
        if ([int]$unauthenticated.StatusCode -ne 401) { throw 'HTTP auth expected 401 without a bearer token.' }
    }
    finally {
        $unauthenticated.Dispose()
    }
    $http.DefaultRequestHeaders.Authorization = [System.Net.Http.Headers.AuthenticationHeaderValue]::new('Bearer', $token)
    Write-Host 'PASS HTTP auth'
    $readHttpPage = {
        param([string]$Cursor)
        $path = "$($sessionsPath)?limit=25"
        if ($Cursor) { $path += "&cursor=$([Uri]::EscapeDataString($Cursor))" }
        Invoke-HttpJson $path
    }
    $null = Find-ListedSession (& $readHttpPage '') $readHttpPage 'HTTP'
    Write-Host 'PASS HTTP list'
    Assert-SessionHistory (Invoke-HttpJson $historyPath) 'HTTP history' -ExistingTurnId $existingTurnId
    Write-Host 'PASS HTTP history'

    $runId = [Guid]::NewGuid().ToString('N')
    Write-Host "Appending two test turns to session $SessionId (run $runId)."
    $cliText = "SessionHub CLI smoke test $runId. Reply with OK only."
    $cliEvents = @((Invoke-ProxyCommand 'send' @($SessionId, $cliText)) -split '\r?\n' |
        Where-Object { $_ } | ForEach-Object { ConvertFrom-Json -InputObject $_ })
    Assert-CompletedTurn $cliEvents 'CLI send' -PreviousTurnId $existingTurnId
    $cliTurnId = $cliEvents[0].turnId
    $afterCli = ConvertFrom-Json -InputObject (Invoke-ProxyCommand 'history' @($SessionId))
    Assert-SessionHistory $afterCli 'CLI history after send' -ExistingTurnId $existingTurnId
    Assert-MessageWrittenBack $afterCli $cliText 'CLI send' -TurnId $cliTurnId
    Write-Host 'PASS CLI send and original-session write-back'

    $httpText = "SessionHub HTTP smoke test $runId. Reply with OK only."
    $httpEvents = @(Invoke-HttpTurn "$sessionPath/messages" $httpText)
    Assert-CompletedTurn $httpEvents 'HTTP send' -PreviousTurnId $cliTurnId
    $httpTurnId = $httpEvents[0].turnId
    $afterHttp = Invoke-HttpJson $historyPath
    Assert-SessionHistory $afterHttp 'HTTP history after both sends' -ExistingTurnId $existingTurnId
    Assert-MessageWrittenBack $afterHttp $cliText 'HTTP history after both sends' -TurnId $cliTurnId
    Assert-MessageWrittenBack $afterHttp $httpText 'HTTP send' -TurnId $httpTurnId
    Write-Host 'PASS HTTP send and original-session write-back'
}
finally {
    [Console]::OutputEncoding = $originalEncoding
    if ($null -ne $http) { $http.Dispose() }
    if ($null -ne $server) {
        try {
            if (-not $server.HasExited) { $server.Kill() }
            $null = $server.WaitForExit(5000)
        }
        finally {
            $server.Dispose()
        }
    }
}
Write-Host "PASS SessionHub acceptance ($SessionId)"
