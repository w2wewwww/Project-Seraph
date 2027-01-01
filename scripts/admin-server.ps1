# lilypad 存档管理后台（本地小服务）
# 作用：把门户的「整份导出 / 覆盖导入」包一层，给浏览器里的编辑器页面用。
# 用法： powershell -NoProfile -ExecutionPolicy Bypass -File admin-server.ps1
param(
    [int]$Port = 8766,
    [string]$PortalBase = "http://127.0.0.1:8443",
    [string]$MasterDir = "",
    [string]$BackupDir = "",
    [string]$NameDir = ""
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
if (-not $MasterDir) { $MasterDir = Join-Path $root "masterdata\gamedata\master" }
if (-not $BackupDir)  { $BackupDir = Join-Path $root "backups" }
if (-not $NameDir)    { $NameDir = Join-Path $root "masterdata\names" }
New-Item -ItemType Directory -Force -Path $BackupDir | Out-Null
# lilypad admin API token（存档修改直连用）
$AdminToken = ""
$cfgPath = Join-Path $root "lilypad\config.local.yaml"
if (Test-Path $cfgPath) {
    $m = Select-String -Path $cfgPath -Pattern 'adminToken:\s*"([^"]+)"'
    if ($m) { $AdminToken = $m.Matches[0].Groups[1].Value }
}
New-Item -ItemType Directory -Force -Path $NameDir | Out-Null

$PortalBase = $PortalBase.TrimEnd('/')
$htmlPath   = Join-Path $PSScriptRoot "admin.html"
$encUtf8    = New-Object System.Text.UTF8Encoding($false)
$sessions   = @{}   # token -> @{ WebSession = <WebRequestSession> }

function Send-Json($res, [int]$code, $obj) {
    $bytes = $encUtf8.GetBytes(($obj | ConvertTo-Json -Depth 6 -Compress))
    $res.StatusCode = $code
    $res.ContentType = "application/json; charset=utf-8"
    $res.ContentLength64 = $bytes.Length
    $res.OutputStream.Write($bytes, 0, $bytes.Length)
    $res.Close()
}

function Send-Text($res, [int]$code, $contentType, $bytes) {
    $res.StatusCode = $code
    $res.ContentType = $contentType
    $res.ContentLength64 = $bytes.Length
    $res.OutputStream.Write($bytes, 0, $bytes.Length)
    $res.Close()
}

function Read-Body($req) {
    $sr = New-Object System.IO.StreamReader($req.InputStream, $encUtf8)
    $text = $sr.ReadToEnd(); $sr.Close(); return $text
}

$backupKept = 60
function Save-Backup([string]$kind, [string]$uid, [string]$text) {
    $name = "archive-$uid-$(Get-Date -Format 'yyyyMMdd-HHmmss')-$kind.json"
    $full = Join-Path $BackupDir $name
    [System.IO.File]::WriteAllBytes($full, $encUtf8.GetBytes($text))
    # 只留最近若干份，避免 340KB 一份无限堆积
    $all = @(Get-ChildItem -Path $BackupDir -Filter "archive-*.json" -ErrorAction SilentlyContinue | Sort-Object LastWriteTime -Descending)
    if ($all.Count -gt $backupKept) { $all | Select-Object -Skip $backupKept | Remove-Item -Force }
    return $full
}

function Portal-Get($ws, [string]$path, [switch]$NoFollow) {
    # 返回 @{ Code; FinalPath; Location; Content }
    $uri = "$PortalBase$path"
    try {
        if ($NoFollow) {
            $r = Invoke-WebRequest -Uri $uri -WebSession $ws -UseBasicParsing -MaximumRedirection 0 -ErrorAction Stop
        } else {
            $r = Invoke-WebRequest -Uri $uri -WebSession $ws -UseBasicParsing -ErrorAction Stop
        }
        return @{ Code = [int]$r.StatusCode; FinalPath = $r.BaseResponse.ResponseUri.AbsolutePath;
                 Location = ""; Content = $r.Content }
    } catch {
        $resp = $_.Exception.Response
        if ($resp) {
            $loc = if ($resp.Headers["Location"]) { $resp.Headers["Location"] } else { "" }
            return @{ Code = [int]$resp.StatusCode; FinalPath = ([Uri]$resp.ResponseUri).AbsolutePath; Location = $loc; Content = "" }
        }
        throw
    }
}

function Portal-Login($email, $password) {
    $ws = New-Object Microsoft.PowerShell.Commands.WebRequestSession
    $body = @{ email = $email; password = $password }
    try {
        Invoke-WebRequest -Uri "$PortalBase/login" -Method Post -Body $body -WebSession $ws -UseBasicParsing -ErrorAction Stop | Out-Null
    } catch {
        if (-not $_.Exception.Response) { throw }
    }
    $acct = Portal-Get $ws "/account"
    if ($acct.FinalPath -ne "/account") { throw "登录失败：邮箱或密码不正确（或被门户拒绝）" }
    return $ws
}

function Portal-Csrf($ws) {
    $page = Portal-Get $ws "/transfer"
    if ($page.FinalPath -ne "/transfer") { throw "门户会话已失效，请重新登录" }
    $m = [regex]::Match($page.Content, 'name="csrf" value="([^"]+)"')
    if (-not $m.Success) { throw "未能从 /transfer 页面取到 csrf token" }
    return $m.Groups[1].Value
}

function Portal-Import($ws, $jsonText, [bool]$withGems) {
    $csrf = Portal-Csrf $ws
    $boundary = "----lilypadAdmin" + [guid]::NewGuid().ToString("N")
    $ms = New-Object System.IO.MemoryStream

    function Add-TextPart([System.IO.MemoryStream]$ms, [string]$name, [string]$value) {
        $head = "--$boundary`r`nContent-Disposition: form-data; name=`"$name`"`r`n`r`n$value`r`n"
        $b = $encUtf8.GetBytes($head); $ms.Write($b, 0, $b.Length)
    }

    Add-TextPart $ms "csrf" $csrf
    $head = "--$boundary`r`nContent-Disposition: form-data; name=`"archive`"; filename=`"archive.json`"`r`nContent-Type: application/json`r`n`r`n"
    $b = $encUtf8.GetBytes($head); $ms.Write($b, 0, $b.Length)
    $b = $encUtf8.GetBytes($jsonText); $ms.Write($b, 0, $b.Length)
    $b = $encUtf8.GetBytes("`r`n"); $ms.Write($b, 0, $b.Length)
    if ($withGems) { Add-TextPart $ms "with_gems" "on" }
    $b = $encUtf8.GetBytes("--$boundary--`r`n"); $ms.Write($b, 0, $b.Length)

    $req = [System.Net.HttpWebRequest]::Create("$PortalBase/transfer/import")
    $req.Method = "POST"
    $req.ContentType = "multipart/form-data; boundary=$boundary"
    $req.AllowAutoRedirect = $false
    # PS 5.1 的 WebRequestSession.CookieContainer 是 null，真正的容器在 .Cookies 上（它就是 CookieContainer 实例）
    $req.CookieContainer = $ws.Cookies
    $req.ContentLength = $ms.Length
    $ms.Position = 0
    $dst = $req.GetRequestStream()
    $ms.CopyTo($dst)
    $dst.Close(); $ms.Dispose()

    try { $resp = $req.GetResponse() } catch [System.Net.WebException] { $resp = $_.Exception.Response }
    if (-not $resp) { throw "导入请求未能送达门户" }
    $code = [int]$resp.StatusCode
    $loc  = if ($resp.Headers["Location"]) { [string]$resp.Headers["Location"] } else { "" }
    $body = ""
    try { $sr = New-Object System.IO.StreamReader($resp.GetResponseStream(), $encUtf8); $body = $sr.ReadToEnd(); $sr.Close() } catch {}
    $resp.Close()
    return @{ Code = $code; Location = $loc; Body = $body }
}

Write-Host "lilypad 存档管理后台"
Write-Host "  门户地址 : $PortalBase"
Write-Host "  master   : $MasterDir"
Write-Host "  备份目录 : $BackupDir"
Write-Host "  名称词典 : $NameDir"
Write-Host "  打开浏览器访问 http://127.0.0.1:$Port/   (Ctrl+C 停止)"

$listener = New-Object System.Net.HttpListener
$listener.Prefixes.Add("http://127.0.0.1:$Port/")
$listener.Start()

try {
    while ($listener.IsListening) {
        $ctx = $listener.GetContext()
        $req = $ctx.Request; $res = $ctx.Response
        $method = $req.HttpMethod; $path = $req.Url.AbsolutePath
        try {
            if ($method -eq "GET" -and ($path -eq "/" -or $path -eq "/index.html")) {
                $bytes = [System.IO.File]::ReadAllBytes($htmlPath)
                Send-Text $res 200 "text/html; charset=utf-8" $bytes
            }
            elseif ($method -eq "POST" -and $path -eq "/api/save/modify") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $body = Read-Body $req
                try {
                    $raw = Invoke-RestMethod -Uri "http://127.0.0.1:8443/api/admin/save/modify" -Method Post -Headers @{"X-Admin-Token"=$AdminToken} -ContentType "application/json" -Body $body -TimeoutSec 30
                    Send-Json $res 200 $raw
                } catch { Send-Json $res 500 @{ ok = $false; error = $_.Exception.Message } }
            }
            elseif ($method -eq "GET" -and $path -eq "/api/save/state") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $q = $req.QueryString["userId"]
                $qs = if ($q) { "?userId=" + [uri]::EscapeDataString($q) } else { "" }
                try {
                    $raw = Invoke-RestMethod -Uri ("http://127.0.0.1:8443/api/admin/save/state" + $qs) -Headers @{"X-Admin-Token"=$AdminToken} -TimeoutSec 15
                    Send-Json $res 200 $raw
                } catch { Send-Json $res 500 @{ ok = $false; error = $_.Exception.Message } }
            }
            elseif ($method -eq "GET" -and $path -eq "/api/health") {
                Send-Json $res 200 @{ ok = $true; portalBase = $PortalBase; masterDir = $MasterDir
                                      backupDir = $BackupDir; nameDir = $NameDir; sessions = $sessions.Count }
            }
            elseif ($method -eq "POST" -and $path -eq "/api/login") {
                $p = Read-Body $req | ConvertFrom-Json
                $ws = Portal-Login ([string]$p.email) ([string]$p.password)
                $token = [guid]::NewGuid().ToString("N")
                $sessions[$token] = @{ WebSession = $ws }
                Send-Json $res 200 @{ ok = $true; token = $token }
            }
            elseif ($method -eq "POST" -and $path -eq "/api/logout") {
                $token = $req.Headers["X-Tool-Token"]
                if ($token) { $sessions.Remove($token) | Out-Null }
                Send-Json $res 200 @{ ok = $true }
            }
            elseif ($method -eq "GET" -and $path -eq "/api/export") {
                $token = $req.Headers["X-Tool-Token"]
                if (-not $token -or -not $sessions.ContainsKey($token)) { Send-Json $res 401 @{ ok = $false; error = "未登录" }; continue }
                $r = Portal-Get $sessions[$token].WebSession "/transfer/export"
                if ($r.FinalPath -ne "/transfer/export" -or -not $r.Content) {
                    Send-Json $res 401 @{ ok = $false; error = "门户会话已失效，请重新登录" }
                } else {
                    $uid = [regex]::Match($r.Content, '"userId":\s*(\d+)').Groups[1].Value
                    if ($uid) { try { Save-Backup "server" $uid $r.Content | Out-Null } catch { Write-Host "备份失败: $($_.Exception.Message)" } }
                    Send-Text $res 200 "application/json; charset=utf-8" $encUtf8.GetBytes($r.Content)
                }
            }
            elseif ($method -eq "POST" -and $path -eq "/api/import") {
                $token = $req.Headers["X-Tool-Token"]
                if (-not $token -or -not $sessions.ContainsKey($token)) { Send-Json $res 401 @{ ok = $false; error = "未登录" }; continue }
                $withGems = ($req.Headers["X-With-Gems"] -eq "1")
                $jsonText = Read-Body $req
                $uid = [regex]::Match($jsonText, '"userId":\s*(\d+)').Groups[1].Value
                if (-not $uid) { Send-Json $res 400 @{ ok = $false; error = "提交内容里找不到 userId，已拒绝写回" }; continue }
                $ws = $sessions[$token].WebSession
                # 覆盖式导入不可撤销，所以先把「被覆盖的现状」落盘；拿不到现状就拒绝写回
                $cur = Portal-Get $ws "/transfer/export"
                if ($cur.FinalPath -ne "/transfer/export" -or -not $cur.Content) {
                    Send-Json $res 409 @{ ok = $false; error = "写回前无法取得服务器现状，为防丢档已中止" }; continue
                }
                $bak = Save-Backup "before" $uid $cur.Content
                $r = Portal-Import $ws $jsonText $withGems
                # 门户写回成功返回 200 + <div class="flash">Imported …；失败用 class="flash error"；会话丢了则 303 → /login
                $ok = ($r.Code -eq 200 -and $r.Body -match 'class="flash"[^>]*>Imported')
                if ($ok) {
                    $note = [regex]::Match($r.Body, 'class="flash"[^>]*>([^<]+)').Groups[1].Value
                } elseif ($r.Body -match 'class="flash error"[^>]*>([^<]+)') {
                    $note = [regex]::Match($r.Body, 'class="flash error"[^>]*>([^<]+)').Groups[1].Value
                } elseif ($r.Code -eq 303 -and $r.Location -match "/login") {
                    $note = "门户会话已失效，请重新登录"
                } else {
                    $note = ($r.Body -replace "<[^>]+>", " " -replace "\s+", " ").Trim()
                    if ($note.Length -gt 300) { $note = $note.Substring(0, 300) }
                }
                $note = ($note -replace "&#43;", "+" -replace "&#39;", "'" -replace "&quot;", '"' -replace "&lt;", "<" -replace "&gt;", ">" -replace "&amp;", "&")
                $written = ""
                if ($ok) { $written = Save-Backup "written" $uid $jsonText }
                Send-Json $res $(if ($ok) { 200 } else { 502 }) @{ ok = $ok; httpCode = $r.Code
                    message = $note; backup = $bak; written = $written; error = $(if ($ok) { "" } else { $note }) }
            }
            elseif ($method -eq "GET" -and $path -eq "/api/backups") {
                $items = @(Get-ChildItem -Path $BackupDir -Filter "archive-*.json" -ErrorAction SilentlyContinue |
                    Sort-Object LastWriteTime -Descending | Select-Object -First 80 | ForEach-Object {
                        @{ name = $_.Name; size = $_.Length; mtime = $_.LastWriteTime.ToString("yyyy-MM-dd HH:mm:ss") } })
                Send-Json $res 200 @{ ok = $true; dir = $BackupDir; kept = $backupKept; items = $items }
            }
            elseif ($method -eq "GET" -and $path -like "/api/backup/*") {
                $name = [System.Uri]::UnescapeDataString(($path -split "/api/backup/")[1])
                if ($name -notmatch '^archive-[0-9]+-[0-9]{8}-[0-9]{6}(?:-[0-9]+)?(?:-[a-z]+)?\.json$') { Send-Json $res 400 @{ ok = $false; error = "非法文件名" }; continue }
                $full = [System.IO.Path]::GetFullPath((Join-Path $BackupDir $name))
                if (-not $full.StartsWith($BackupDir, [StringComparison]::OrdinalIgnoreCase) -or -not (Test-Path $full)) {
                    Send-Json $res 404 @{ ok = $false; error = "备份不存在" }; continue
                }
                Send-Text $res 200 "application/json; charset=utf-8" ([System.IO.File]::ReadAllBytes($full))
            }
            elseif ($method -eq "GET" -and $path -like "/master/*") {
                $name = [System.Uri]::UnescapeDataString(($path -split "/master/")[1])
                if ($name -notmatch '^Master[A-Za-z0-9_]+\.json$') { Send-Json $res 400 @{ ok = $false; error = "非法文件名" }; continue }
                $full = [System.IO.Path]::GetFullPath((Join-Path $MasterDir $name))
                if (-not $full.StartsWith($MasterDir, [StringComparison]::OrdinalIgnoreCase) -or -not (Test-Path $full)) {
                    Send-Json $res 404 @{ ok = $false; error = "文件不存在" }; continue
                }
                $bytes = [System.IO.File]::ReadAllBytes($full)
                $res.StatusCode = 200
                $res.ContentType = "application/json; charset=utf-8"
                $res.ContentLength64 = $bytes.Length
                $res.OutputStream.Write($bytes, 0, $bytes.Length)
                $res.Close()
            }
            elseif ($method -eq "GET" -and $path -eq "/api/names") {
                $token = $req.Headers["X-Tool-Token"]
                if (-not $token -or -not $sessions.ContainsKey($token)) { Send-Json $res 401 @{ ok = $false; error = "未登录" }; continue }
                $files = [ordered]@{}
                foreach ($f in @(Get-ChildItem -Path $NameDir -Filter "*.json" -ErrorAction SilentlyContinue | Sort-Object Name)) {
                    $files[$f.BaseName] = [System.IO.File]::ReadAllText($f.FullName, $encUtf8)
                }
                Send-Json $res 200 @{ ok = $true; dir = $NameDir; files = $files }
            }
            elseif ($method -eq "POST" -and $path -eq "/api/names") {
                $token = $req.Headers["X-Tool-Token"]
                if (-not $token -or -not $sessions.ContainsKey($token)) { Send-Json $res 401 @{ ok = $false; error = "未登录" }; continue }
                $p = Read-Body $req | ConvertFrom-Json
                $lang = [string]$p.lang
                $text = [string]$p.json
                if ($lang -notmatch '^[a-z]{2}(-[A-Za-z]{2,4})?$') { Send-Json $res 400 @{ ok = $false; error = "语言代码不合法" }; continue }
                if ($text.Length -gt 2000000) { Send-Json $res 400 @{ ok = $false; error = "词典过大（>2MB）" }; continue }
                $parsed = $null
                try { $parsed = $text | ConvertFrom-Json } catch { }
                if ($null -eq $parsed -or $text -notmatch '^\s*\{') {
                    Send-Json $res 400 @{ ok = $false; error = "词典必须是 JSON 对象" }; continue
                }
                $full = [System.IO.Path]::GetFullPath((Join-Path $NameDir "$lang.json"))
                if (-not $full.StartsWith($NameDir, [StringComparison]::OrdinalIgnoreCase)) {
                    Send-Json $res 400 @{ ok = $false; error = "非法路径" }; continue
                }
                $tmp = "$full.$([guid]::NewGuid().ToString('N')).tmp"
                [System.IO.File]::WriteAllText($tmp, $text, $encUtf8)
                Move-Item -Force $tmp $full
                Send-Json $res 200 @{ ok = $true; file = $full; bytes = $text.Length }
            }
            else {
                Send-Json $res 404 @{ ok = $false; error = "no such route: $method $path" }
            }
        } catch {
            $msg = $_.Exception.Message
            try { Send-Json $res 500 @{ ok = $false; error = $msg } } catch {}
        }
    }
} finally {
    $listener.Stop()
    Write-Host "已停止"
}
