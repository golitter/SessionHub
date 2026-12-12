#Requires -Version 5.1
# Exercise the acceptance script's real assertions without starting a proxy
# or writing to a user's Codex session. No Pester installation is required.
Set-StrictMode -Version 1.0
$ErrorActionPreference = 'Stop'
$tokens = $parseErrors = $null
$tree = [System.Management.Automation.Language.Parser]::ParseFile(
    (Join-Path $PSScriptRoot 'test-windows-codex.ps1'), [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count) { throw $parseErrors[0] }
foreach ($node in $tree.FindAll({
    param($ast)
    $ast -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $ast.Name.StartsWith('Assert-')
}, $false)) {
    . ([scriptblock]::Create($node.Extent.Text))
}

$SessionId = 'session-a'
$events = @'
[
  {"type":"turn.accepted","sessionId":"session-a","turnId":"turn-A"},
  {"method":"item/completed","params":{"threadId":"session-a","turnId":"turn-A","item":{"type":"agentMessage","text":"OK"}}},
  {"method":"turn/completed","params":{"threadId":"session-a","turn":{"id":"turn-A","status":"completed"}}}
]
'@ | ConvertFrom-Json
$historyJson = @'
{"sessionId":"session-a","turns":[
  {"id":"turn-A","status":"completed","items":[
    {"type":"userMessage","content":[{"type":"text","text":"fixture"}]},
    {"type":"agentMessage","text":"OK"}
  ]},
  {"id":"initial","status":"completed","items":[]}
]}
'@

function Test-WriteBack {
    Assert-SessionHistory $history 'History' 'initial'
    Assert-MessageWrittenBack $history 'fixture' 'CLI send' -TurnId $events[0].turnId
}

$unexpected = @()
$history = $historyJson | ConvertFrom-Json
Assert-CompletedTurn $events 'CLI send' -PreviousTurnId 'initial'
Test-WriteBack
foreach ($case in 'wrong turn', 'failed', 'inProgress', 'no reply', 'early reply', 'duplicate message', 'reused turn') {
    $history = $historyJson | ConvertFrom-Json
    $turn = $history.turns[0]
    switch ($case) {
        'wrong turn'        { $turn.id = 'turn-B' }
        'failed'            { $turn.status = 'failed' }
        'inProgress'        { $turn.status = 'inProgress' }
        'duplicate message' { $turn.items += $turn.items[0] }
        'no reply'          { $turn.items[1].text = '' }
        'early reply'       { $turn.items = $turn.items[1..0] }
    }
    try {
        if ($case -eq 'reused turn') {
            Assert-CompletedTurn $events 'HTTP send' -PreviousTurnId 'turn-A'
        } else {
            Test-WriteBack
        }
        $unexpected += $case
    }
    catch {
        if ($_.Exception.Message -notlike '*send*') { throw }
    }
}
if ($unexpected.Count) { throw "Accepted invalid results: $($unexpected -join ', ')" }
Write-Host 'PASS Codex acceptance assertions'
