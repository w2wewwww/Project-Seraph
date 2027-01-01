# Start PostgreSQL (127.0.0.1:5432)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$pg   = Join-Path $root "postgres\pgsql\bin"
$data = Join-Path $root "pgdata"
& (Join-Path $pg "pg_ctl.exe") -D $data -l (Join-Path $root "logs\postgres.log") -w start
