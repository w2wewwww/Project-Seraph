# 对比冻结池与正常池在 MasterLottery/MasterLotteryShop 中的字段差异
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$dir = 'C:\Users\Silent\Documents\seraph\masterdata\gamedata\master'
$lot  = (Get-Content "$dir\MasterLottery.json" -Raw -Encoding UTF8 | ConvertFrom-Json).items
$shop = (Get-Content "$dir\MasterLotteryShop.json" -Raw -Encoding UTF8 | ConvertFrom-Json).items
$ids = @{
    '62001971(冻结)' = 62001971; '62008311(冻结)' = 62008311; '62008302(冻结)' = 62008302
    '62000071(正常)' = 62000071; '62000291(正常)' = 62000291; '62004092(正常)' = 62004092
}
foreach ($k in $ids.Keys) {
    $l = $lot | Where-Object { $_.id -eq $ids[$k] }
    if (-not $l) { "$k : MasterLottery 无此行"; continue }
    $s = $shop | Where-Object { $_.id -eq $l.masterLotteryShopId }
    '{0}' -f $k
    '  lottery : id={0} shop={1} consumeType={2} ticket={3} gem={4} limitDraw={5} limitDaily={6} replaceStep={7}/{8} gauge={9}' -f `
        $l.id, $l.masterLotteryShopId, $l.consumeType, $l.consumeItemId, $l.gemCost, $l.limitDrawCount, $l.limitDailyDrawCount, $l.replaceRateGroupStep, $l.replaceMasterLotteryRateGroupId, $l.canIncreasingLotteryGauge
    if ($s) {
        '  shop    : id={0} name={1} displayType={2} tabType={3} gaugeLabel={4} encore={5} isSelectTicket={6} isSelectList={7} announce={8}' -f `
            $s.id, $s.name, $s.displayType, $s.tabType, $s.masterLotteryGaugeLabel, $s.masterLotteryEncoreLabel, $s.isSelectTicket, $s.isSelectList, $s.announcementId
    } else { '  shop    : 不存在 shopId=' + $l.masterLotteryShopId }
}
