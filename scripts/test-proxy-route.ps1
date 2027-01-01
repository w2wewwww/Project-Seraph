[Console]::OutputEncoding=[Text.Encoding]::UTF8
Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" | Where-Object { $_.CommandLine -match 'server-admin-server' } | ForEach-Object { Write-Output ('proxy pid='+$_.ProcessId+' start='+$_.CreationDate) }
try {
	$r=Invoke-WebRequest -Uri 'http://127.0.0.1:8767/api/admin/gift/grant' -Method Post -ContentType 'application/json' -Body '{}' -UseBasicParsing -TimeoutSec 5
	Write-Output ('grant via proxy: HTTP '+[int]$r.StatusCode+' body='+$r.Content)
} catch {
	$code=''
	if ($_.Exception.Response) { $code=[int]$_.Exception.Response.StatusCode }
	$body=''
	try { $body=(New-Object IO.StreamReader($_.Exception.Response.GetResponseStream())).ReadToEnd() } catch {}
	Write-Output ('grant via proxy: HTTP '+$code+' body='+$body)
}
