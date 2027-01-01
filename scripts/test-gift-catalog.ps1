[Console]::OutputEncoding=[Text.Encoding]::UTF8
Add-Type -AssemblyName System.Net.Http
$h=New-Object System.Net.Http.HttpClient
$h.Timeout=[TimeSpan]::FromSeconds(10)
$h.DefaultRequestHeaders.Add('X-Admin-Token','2cf0fe18d0c44b68b89cc6516aec6942')
$j=$h.GetStringAsync('http://127.0.0.1:8443/api/admin/gift/catalog').GetAwaiter().GetResult() | ConvertFrom-Json
Write-Output ('catalog direct: ok='+$j.ok+' items='+$j.items.Count)
$sample=$j.items | Where-Object { $_.id -eq 7040009 } | Select-Object -First 1
Write-Output ('sample 7040009: '+$sample.name)
# via proxy without tool token: expect 401 (route matched) not 404
try {
	$r=Invoke-WebRequest -Uri 'http://127.0.0.1:8767/api/admin/gift/catalog' -UseBasicParsing -TimeoutSec 5
	Write-Output ('catalog via proxy: HTTP '+[int]$r.StatusCode)
} catch {
	$code=0
	if ($_.Exception.Response) { $code=[int]$_.Exception.Response.StatusCode }
	Write-Output ('catalog via proxy: HTTP '+$code+' (401=route matched, 404=missing)')
}
