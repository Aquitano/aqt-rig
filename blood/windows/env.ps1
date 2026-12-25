# Gives this shell and the compiler what Visual Studio's own prompt has.
$vs = & "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
Import-Module (Join-Path $vs 'Common7\Tools\Microsoft.VisualStudio.DevShell.dll')
Enter-VsDevShell -VsInstallPath $vs -Arch amd64 -HostArch amd64 -SkipAutomaticLocation | Out-Null
$env:PATH = "$env:ProgramFiles\LLVM\bin;$env:PATH"
$llvm = Join-Path $env:ProgramFiles 'LLVM\bin'
if ($env:GITHUB_PATH) { $llvm | Out-File -FilePath $env:GITHUB_PATH -Encoding utf8 -Append }
$store = Join-Path (Get-Location) 'compiler\std-store'
if (Test-Path $store) {
    $env:BLOOD_STD_STORE = $store
    if ($env:GITHUB_ENV) { "BLOOD_STD_STORE=$store" | Out-File -FilePath $env:GITHUB_ENV -Encoding utf8 -Append }
}
