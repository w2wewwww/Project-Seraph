# 查看 MasterLotteryRate 覆盖范围：组数量、ID 分布、白名单组是否存在
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$dir = 'C:\Users\Silent\Documents\seraph\masterdata\gamedata\master'
$rate = (Get-Content "$dir\MasterLotteryRate.json" -Raw -Encoding UTF8 | ConvertFrom-Json).items
'rate 行数: ' + $rate.Count
$groups = $rate | ForEach-Object { [string]$_.masterLotteryRateGroupId } | Sort-Object -Unique
'概率组数量: ' + $groups.Count
'最小/最大组 ID: ' + $groups[0] + ' / ' + $groups[-1]
'638 开头的组: ' + @($groups | Where-Object { $_ -match '^638' }).Count
'639 开头的组: ' + @($groups | Where-Object { $_ -match '^639' }).Count
foreach ($g in @('63001100','63002100','63017100','63828100','63921100')) {
    $has = $groups -contains $g
    '组 {0}: {1}' -f $g, $(if ($has) { '存在' } else { '不存在' })
}
# MasterLotteryRate 文件大小与 Reward 对照
$rf = Get-Item "$dir\MasterLotteryRate.json"; 'MasterLotteryRate.json 大小: {0:N0} KB' -f ($rf.Length/1KB)
$wf = Get-Item "$dir\MasterLotteryReward.json"; 'MasterLotteryReward.json 大小: {0:N0} KB' -f ($wf.Length/1KB)
