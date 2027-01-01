# Start the validated shared backend; both platform artifacts use one source.
[CmdletBinding()]
param([string]$BuildDirectory = '', [switch]$CheckOnly)
$ErrorActionPreference = 'Stop'
& (Join-Path $PSScriptRoot 'update-server.ps1') @PSBoundParameters
