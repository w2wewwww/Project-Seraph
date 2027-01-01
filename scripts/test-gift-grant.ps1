[Console]::OutputEncoding=[Text.Encoding]::UTF8
Add-Type -AssemblyName System.Net.Http
$h=New-Object System.Net.Http.HttpClient
$h.Timeout=[TimeSpan]::FromSeconds(10)
$h.DefaultRequestHeaders.Add('X-Admin-Token','2cf0fe18d0c44b68b89cc6516aec6942')
$g=$h.GetStringAsync('http://127.0.0.1:8443/api/admin/shop-packs').GetAwaiter().GetResult()
Write-Output ('shop-packs: 200 len='+$g.Length)
$c=New-Object System.Net.Http.StringContent('{"category":1,"itemId":7040009,"num":1}',[Text.Encoding]::UTF8,'application/json')
$r1=$h.PostAsync('http://127.0.0.1:8443/api/admin/gift/grant',$c).GetAwaiter().GetResult()
$b1=$r1.Content.ReadAsStringAsync().GetAwaiter().GetResult()
Write-Output ('grant: '+$b1)
$l=$h.GetStringAsync('http://127.0.0.1:8443/api/admin/gift/list').GetAwaiter().GetResult()
$j=$l | ConvertFrom-Json
Write-Output ('list: uid='+$j.userId+' pending='+$j.pending)
$first=$j.gifts | Select-Object -First 1
Write-Output ('first: giftId='+$first.giftId+' cat='+$first.category+' item='+$first.itemId+' num='+$first.num+' received='+$first.received)
