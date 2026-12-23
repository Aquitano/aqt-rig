# Builds a program from the LLVM IR that `blood build --emit ir --target x86_64-pc-windows-msvc` wrote.
# Unlike the bootstrap.ps1 beside that IR it compiles on every processor and links the C runtime into
# the program, which then starts on a Windows without VCRUNTIME140.dll.
param(
    [Parameter(Mandatory)] [string] $From,
    [Parameter(Mandatory)] [string] $To,
    [string[]] $Include = @(),
    [string[]] $Libs = @()
)
$ErrorActionPreference = 'Stop'
$From = (Resolve-Path $From).Path
$To = [IO.Path]::GetFullPath($To, (Get-Location).Path)
$Include = @($Include | ForEach-Object { "-I$((Resolve-Path $_).Path)" })
Push-Location $From
$manifest = Get-Content MANIFEST.txt
function Flags($name) {
    $line = $manifest | Where-Object { $_.StartsWith("${name}: ") } | Select-Object -First 1
    if (-not $line) { return @() }
    @($line.Substring($name.Length + 2) -split '\s+' | Where-Object { $_ } | ForEach-Object { $_ -replace '^-fms-runtime-lib=dll$', '-fms-runtime-lib=static' })
}
$ir = Flags 'cflags'
$native = @(Flags 'native-cflags') + $Include
New-Item -ItemType Directory -Force obj | Out-Null
$jobs = @($manifest | ForEach-Object {
    if ($_ -match '^([0-9]{4}-[^ ]+\.ll) [0-9]') { @{ source = $Matches[1]; flags = $ir } }
    elseif ($_ -match '^native-src: ([^ ]+) [0-9]') { @{ source = $Matches[1]; flags = $native } }
})
$jobs | ForEach-Object -ThrottleLimit ([Environment]::ProcessorCount) -Parallel {
    Set-Location $using:From
    $flags = $_.flags
    & clang.exe -c @flags $_.source -o "obj/$($_.source -replace '[/\\]', '_').obj"
    if ($LASTEXITCODE) { throw "clang failed for $($_.source)" }
}
$objects = @(Get-ChildItem obj -Filter *.obj | Sort-Object Name | ForEach-Object { '"' + $_.FullName.Replace('\', '/') + '"' })
if ($objects.Count -ne $jobs.Count) { throw "$($objects.Count) of $($jobs.Count) files compiled" }
$objects += @(Get-ChildItem -Filter *.res | ForEach-Object { '"' + $_.FullName.Replace('\', '/') + '"' })
[IO.File]::WriteAllLines("$From/obj/link.rsp", $objects)
$system = 'kernel32', 'synchronization', 'bcrypt', 'ws2_32', 'legacy_stdio_definitions', 'libcmt', 'libucrt', 'libvcruntime'
& lld-link.exe /NOLOGO /Brepro /SUBSYSTEM:CONSOLE /STACK:8388608 /NODEFAULTLIB:msvcrt /OPT:REF /OPT:SAFEICF /DEBUG:NONE "/OUT:$To" '@obj/link.rsp' @(($system + $Libs) | ForEach-Object { "$_.lib" })
if ($LASTEXITCODE) { throw 'lld-link failed' }
Pop-Location
