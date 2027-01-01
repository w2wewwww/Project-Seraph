# Verify the effective lotteryShop list served to clients (poolsched+).
# Uses the admin API (token read from config.local.yaml) instead of the old
# GET /api/rpc trick, which never decoded msgpack correctly.
$ErrorActionPreference = 'Stop'
$cfg = [System.IO.File]::ReadAllText('C:\Users\Silent\Documents\seraph\lilypad\config.local.yaml')
$tokm = [regex]::Match($cfg, '(?m)^\s*adminToken:\s*"?([0-9A-Za-z\-_]+)"?')
if (-not $tokm.Success) { throw 'adminToken not found in config.local.yaml' }
$g = Invoke-RestMethod -Uri 'http://127.0.0.1:8443/api/admin/lottery-shops' -Headers @{ 'X-Admin-Token' = $tokm.Groups[1].Value } -TimeoutSec 20
'auto=' + $g.auto + ' nowJst=' + $g.nowJst + ' masterLoaded=' + $g.masterLoaded
$eff = @($g.effective)
'lotteryShop total: ' + $eff.Count
$new = @(65001604, 65001605, 65001611, 65001612, 65001614, 65912611, 65922611, 65932611, 65942611, 65952611)
foreach ($id in $new) {
    '{0}: {1}' -f $id, $(if ($eff -contains $id) { 'PRESENT' } else { 'ABSENT' })
}
$ended = @(65000011, 65000012, 65000051)
foreach ($id in $ended) {
    '{0} (should be closed by window): {1}' -f $id, $(if ($eff -contains $id) { 'PRESENT(!)' } else { 'ABSENT (ok)' })
}
$ovr = @($g.shops | Where-Object { $_.override -and $_.override -ne 'auto' })
'manual overrides: ' + $ovr.Count
foreach ($o in $ovr) { '  {0} -> {1}' -f $o.id, $o.override }
