# 修正分析：通过 rate 行的 rewardGroupId 解析 replace 组的卡片集合，验证第10抽归属
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$dir = 'C:\Users\Silent\Documents\seraph\masterdata\gamedata\master'
$rate = (Get-Content "$dir\MasterLotteryRate.json" -Raw -Encoding UTF8 | ConvertFrom-Json).items
$lrew = (Get-Content "$dir\MasterLotteryReward.json" -Raw -Encoding UTF8 | ConvertFrom-Json).items

# 构建 groupId -> 卡片集合 映射
$cardsByGroup = @{}
foreach ($r in $lrew) {
    $gid = [string]$r.groupId
    if (-not $cardsByGroup.ContainsKey($gid)) { $cardsByGroup[$gid] = @{} }
    $cardsByGroup[$gid][[string]$r.rewardId] = $true
}

# rate 组 -> 卡片集合（经 rate 行的 masterLotteryRewardGroupId）
function RateGroupCards([string]$rg) {
    $set = @{}
    @($rate | Where-Object { [string]$_.groupId -eq $rg }) | ForEach-Object {
        $g = [string]$_.masterLotteryRewardGroupId
        if ($g -and $cardsByGroup.ContainsKey($g)) { foreach ($k in $cardsByGroup[$g].Keys) { $set[$k] = $true } }
    }
    return $set
}

$rep28101 = RateGroupCards '63828101'
$base28100 = RateGroupCards '63828100'
'replace 组 63828101 卡片: ' + (($rep28101.Keys | Sort-Object) -join ',')
'基础组 63828100 卡片数: ' + $base28100.Count

# 62008302 的 replace 组 63830101 卡片集合
$rep30101 = RateGroupCards '63830101'
'replace 组 63830101 卡片: ' + (($rep30101.Keys | Sort-Object) -join ',')

'=== 成功 62008302 各响应的 idx9 是否属于 63830101 卡片集 ==='
foreach ($n in @('draw-62008302-ok', 'draw-latest')) {
    $p = "C:\Users\Silent\Documents\seraph\tools\il2cppdumper\decoded\$n.json"
    if (-not (Test-Path $p)) { continue }
    $j = Get-Content $p -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $j.tables.replaceItems.user_lottery_result) { continue }
    $lid = $j.tables.replaceItems.user_lottery_result[0]._masterLotteryId
    $lr = $j.tables.replaceItems.user_lottery_result
    foreach ($row in $lr) {
        $in = $rep30101.ContainsKey([string]$row._masterLotteryRewardId)
        '  {0} lottery={1} idx={2} reward={3} 在replace组: {4}' -f $n, $lid, $row._index, $row._masterLotteryRewardId, $in
    }
}
'=== 冻结 62008282 响应各 idx 是否属于 63828101 卡片集 ==='
$j = Get-Content 'C:\Users\Silent\Documents\seraph\tools\il2cppdumper\decoded\draw-62008282-frozen.json' -Raw -Encoding UTF8 | ConvertFrom-Json
$j.tables.replaceItems.user_lottery_result | ForEach-Object {
    $in = $rep28101.ContainsKey([string]$($_._masterLotteryRewardId))
    '  idx={0} reward={1} 在replace组: {2}' -f $_._index, $_._masterLotteryRewardId, $in
}
