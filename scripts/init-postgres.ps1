# One-shot: initialize PostgreSQL cluster + create lilypad role/database.
# Run once after the EDB binaries zip is extracted to seraph\postgres.
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot          # seraph\
$pg   = Join-Path $root "postgres\pgsql\bin"
$data = Join-Path $root "pgdata"
$logs = Join-Path $root "logs"
$sec  = Join-Path $root "secrets"
New-Item -ItemType Directory -Force -Path $logs, $sec | Out-Null

$superPass = Get-Content (Join-Path $sec "pg_superuser.txt") -Raw
$liliPass  = Get-Content (Join-Path $sec "pg_lilypad.txt") -Raw
$superPass = $superPass.Trim(); $liliPass = $liliPass.Trim()

if (-not (Test-Path (Join-Path $data "PG_VERSION"))) {
    $pwf = Join-Path $sec "initdb_pw.tmp"
    Set-Content -NoNewline -Path $pwf -Value $superPass
    & (Join-Path $pg "initdb.exe") -D $data -U postgres -A scram-sha-256 --pwfile=$pwf -E UTF8
    Remove-Item $pwf -Force
    Write-Host "[init] cluster created at $data"
}

# Start temporarily if not running
& (Join-Path $pg "pg_ctl.exe") -D $data -w status
if ($LASTEXITCODE -ne 0) {
    & (Join-Path $pg "pg_ctl.exe") -D $data -l (Join-Path $logs "postgres.log") -w start
}

$env:PGPASSWORD = $superPass
$psql = Join-Path $pg "psql.exe"
# Use scalar capture: an empty pipeline never invokes ForEach-Object.
$roleExists = & $psql -U postgres -h 127.0.0.1 -tAc "SELECT 1 FROM pg_roles WHERE rolname='lilypad'"
if ($roleExists -ne "1") {
    & $psql -U postgres -h 127.0.0.1 -c "CREATE ROLE lilypad LOGIN PASSWORD '$liliPass';"
}
$dbExists = & $psql -U postgres -h 127.0.0.1 -tAc "SELECT 1 FROM pg_database WHERE datname='lilypad'"
if ($dbExists -ne "1") {
    & $psql -U postgres -h 127.0.0.1 -c "CREATE DATABASE lilypad;"
    & $psql -U postgres -h 127.0.0.1 -d lilypad -c "GRANT ALL ON SCHEMA public TO lilypad;"
}
Remove-Item Env:PGPASSWORD
Write-Host "[init] PostgreSQL ready: db=lilypad role=lilypad"
