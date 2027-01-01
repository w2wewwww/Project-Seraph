# lilypad server admin panel (local bridge) - pool management subpage
# Serves the HTML UI and proxies the game server /api/admin/* endpoints.
# The admin token is read from config.local.yaml and never sent to the browser.
# Usage: powershell -NoProfile -ExecutionPolicy Bypass -File server-admin-server.ps1
param(
    [int]$Port = 8767,
    [string]$ConfigPath = "C:\Users\Silent\Documents\seraph\lilypad\config.local.yaml",
    [string]$LilypadBase = ""
)
$ErrorActionPreference = "Stop"
$encUtf8   = New-Object System.Text.UTF8Encoding($false)
$htmlPath  = Join-Path $PSScriptRoot "server-admin.html"

if (-not (Test-Path $ConfigPath)) { throw "config not found: $ConfigPath" }
$cfgText = [System.IO.File]::ReadAllText($ConfigPath, $encUtf8)

$adminToken = ""
$m = [regex]::Match($cfgText, '(?m)^\s*adminToken:\s*"?([0-9A-Za-z\-_]+)"?')
if ($m.Success) { $adminToken = $m.Groups[1].Value }
if (-not $adminToken) { throw "adminToken is empty in $ConfigPath - the game server admin API is disabled" }

if (-not $LilypadBase) {
    $listenPort = 8443
    $ml = [regex]::Match($cfgText, '(?m)^\s*listen:\s*"?:?(\d+)"?')
    if ($ml.Success) { $listenPort = [int]$ml.Groups[1].Value }
    $LilypadBase = "http://127.0.0.1:$listenPort"
}
$LilypadBase = $LilypadBase.TrimEnd('/')

$sessions = @{}   # tool token -> $true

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

function Game-Request([string]$method, [string]$path, [string]$body) {
    # Calls the game server admin API with the configured token; returns @{ Code; Body }.
    $req = [System.Net.HttpWebRequest]::Create("$LilypadBase$path")
    $req.Method = $method
    $req.Timeout = 15000
    $req.Headers.Add("X-Admin-Token", $adminToken)
    if ($body) {
        $req.ContentType = "application/json"
        $b = $encUtf8.GetBytes($body)
        $req.ContentLength = $b.Length
        $st = $req.GetRequestStream(); $st.Write($b, 0, $b.Length); $st.Close()
    }
    try { $resp = $req.GetResponse() }
    catch [System.Net.WebException] {
        $resp = $_.Exception.Response
        if (-not $resp) { throw "cannot reach lilypad admin api at $LilypadBase : $($_.Exception.Message)" }
    }
    $code = [int]$resp.StatusCode
    $sr = New-Object System.IO.StreamReader($resp.GetResponseStream(), $encUtf8)
    $text = $sr.ReadToEnd(); $sr.Close(); $resp.Close()
    return @{ Code = $code; Body = $text }
}

Write-Host "lilypad server admin panel (pools)"
Write-Host "  lilypad : $LilypadBase"
Write-Host "  config  : $ConfigPath"
Write-Host "  open    : http://127.0.0.1:$Port/   (Ctrl+C to stop)"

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
                $res.Headers.Add("Cache-Control", "no-store")
            Send-Text $res 200 "text/html; charset=utf-8" ([System.IO.File]::ReadAllBytes($htmlPath))
            }
            elseif ($method -eq "GET" -and $path -eq "/api/health") {
                Send-Json $res 200 @{ ok = $true; lilypadBase = $LilypadBase; sessions = $sessions.Count }
            }
            elseif ($method -eq "POST" -and $path -eq "/api/login") {
                $p = Read-Body $req | ConvertFrom-Json
                $tokenIn = [string]$p.token
                if ($tokenIn -ceq $adminToken) {
                    # verify the game server accepts the configured token before issuing a session
                    $probe = Game-Request "GET" "/api/admin/lottery-shops" $null
                    if ($probe.Code -ne 200) {
                        Send-Json $res 502 @{ ok = $false; error = "lilypad admin api returned $($probe.Code) - token mismatch with server config" }
                        continue
                    }
                    $toolToken = [guid]::NewGuid().ToString("N")
                    $sessions[$toolToken] = $true
                    Send-Json $res 200 @{ ok = $true; token = $toolToken }
                } else {
                    Send-Json $res 401 @{ ok = $false; error = "wrong admin token" }
                }
            }
            elseif ($method -eq "POST" -and $path -eq "/api/logout") {
                $t = $req.Headers["X-Tool-Token"]
                if ($t) { $sessions.Remove($t) | Out-Null }
                Send-Json $res 200 @{ ok = $true }
            }
            elseif ($path -eq "/api/server-clock" -and ($method -eq "GET" -or $method -eq "POST")) {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $res.Headers.Add("Cache-Control", "no-store")
                $body = $null
                if ($method -eq "POST") { $body = Read-Body $req }
                $r = Game-Request $method "/api/admin/server-clock" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "GET" -and $path -eq "/api/pools") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $r = Game-Request "GET" "/api/admin/lottery-shops" $null
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "POST" -and $path -eq "/api/pool-override") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $body = Read-Body $req
                $r = Game-Request "POST" "/api/admin/lottery-shops/override" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "GET" -and $path -eq "/api/packs") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $r = Game-Request "GET" "/api/admin/shop-packs" $null
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "POST" -and $path -eq "/api/pack-override") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $body = Read-Body $req
                $r = Game-Request "POST" "/api/admin/shop-packs/override" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "POST" -and $path -eq "/api/pack-purchase") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $body = Read-Body $req
                $r = Game-Request "POST" "/api/admin/shop-packs/purchase" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "POST" -and $path -eq "/api/admin/gift/grant") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $body = Read-Body $req
                $r = Game-Request "POST" "/api/admin/gift/grant" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "GET" -and $path -eq "/api/admin/gift/list") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $r = Game-Request "GET" "/api/admin/gift/list" $null
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "GET" -and $path -eq "/api/admin/gift/catalog") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $r = Game-Request "GET" "/api/admin/gift/catalog" $null
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "POST" -and $path -eq "/api/admin/gift/delete") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $body = Read-Body $req
                $r = Game-Request "POST" "/api/admin/gift/delete" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "GET" -and $path -eq "/api/events") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $r = Game-Request "GET" "/api/admin/events" $null
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "POST" -and $path -eq "/api/event-override") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $body = Read-Body $req
                $r = Game-Request "POST" "/api/admin/events/override" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "GET" -and $path -eq "/api/exchanges") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $res.Headers.Add("Cache-Control", "no-store")
                $r = Game-Request "GET" "/api/admin/exchange-shops" $null
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
            }
            elseif ($method -eq "POST" -and $path -eq "/api/exchange-override") {
                $t = $req.Headers["X-Tool-Token"]
                if (-not $t -or -not $sessions.ContainsKey($t)) { Send-Json $res 401 @{ ok = $false; error = "not logged in" }; continue }
                $res.Headers.Add("Cache-Control", "no-store")
                $body = Read-Body $req
                $r = Game-Request "POST" "/api/admin/exchange-shops/override" $body
                Send-Text $res $r.Code "application/json; charset=utf-8" $encUtf8.GetBytes($r.Body)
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
    Write-Host "stopped"
}
