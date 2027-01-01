param([string]$Path)
$tokens = $null; $errs = $null
[void][System.Management.Automation.PSParser]::Tokenize((Get-Content -Raw $Path), [ref]$errs)
"$([System.IO.Path]::GetFileName($Path)) chars=$((Get-Item $Path).Length) errors=$($errs.Count)"
$errs | ForEach-Object { "  line $($_.Token.StartLine): $($_.Message)" }
