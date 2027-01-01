# Historical server-fix entry point; deploy the current shared backend.
[CmdletBinding()]
param([string]$BuildDirectory = '', [switch]$CheckOnly)
$ErrorActionPreference = 'Stop'
& (Join-Path $PSScriptRoot 'update-server.ps1') @PSBoundParameters
