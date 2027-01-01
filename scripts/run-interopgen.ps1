# 手动运行 interopgen 管线的第 2 步：Il2CppInterop.CLI generate
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$ErrorActionPreference = 'Stop'
$env:DOTNET_ROLL_FORWARD = 'LatestMajor'
$dotnet = 'C:\Users\Silent\Documents\seraph\tools\dotnet-sdk\dotnet\dotnet.exe'
$d = 'C:\Users\Silent\Documents\seraph\tools\il2cppinterop'
$dcli = Join-Path $d 'cli'
$cliDll = Join-Path $dcli 'tools\Il2CppInterop.CLI.dll'
if (-not (Test-Path $cliDll)) {
    if (-not (Test-Path "$d\cli.zip")) { Rename-Item "$d\cli.nupkg" 'cli.zip' }
    if (-not (Test-Path $dcli)) { Expand-Archive "$d\cli.zip" $dcli -Force }
    if (-not (Test-Path $cliDll)) { Get-ChildItem $dcli -Recurse -Filter 'Il2CppInterop.CLI.dll' | ForEach-Object { $cliDll = $_.FullName } }
}
'CLI: ' + $cliDll

$dump = 'C:\Users\Silent\Documents\seraph\tools\il2cppdumper\dump_out'
$build = 'C:\Users\Silent\Documents\seraph\tools\il2cppinterop\gen_out'
$ga = 'E:\SteamLibrary\steamapps\common\HeavenBurnsRed\clientpatch\interop\1a63d373af6fc407\GameAssembly.dll'
New-Item -ItemType Directory -Force $build | Out-Null

& $dotnet $cliDll generate --input (Join-Path $dump 'DummyDll') --output $build --game-assembly $ga 2>&1 | Select-Object -Last 15
'退出码: ' + $LASTEXITCODE
if (Test-Path (Join-Path $build 'Assembly-CSharp.dll')) {
    (Get-ChildItem $build -Filter *.dll | Measure-Object).Count.ToString() + ' 个 interop dll 已生成'
}
