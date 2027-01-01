# Stop PostgreSQL
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
& (Join-Path $root "postgres\pgsql\bin\pg_ctl.exe") -D (Join-Path $root "pgdata") -m fast -w stop
