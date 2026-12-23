# Gets the packages of package.lock. Blood counts the executable bit of a file into the hash of its
# package, and Windows has no such bit, so the hash of `diff` is another one here. The commits stay pinned.
$ErrorActionPreference = 'Stop'
$before = Get-Content package.lock
./compiler/blood.exe pkg lock
if ($LASTEXITCODE) { throw 'blood pkg lock failed' }
$changed = @(Compare-Object $before (Get-Content package.lock) | ForEach-Object InputObject)
$changed
if ($changed.Count -gt 2 -or $changed -notmatch '^\s*hash: ') { throw 'package.lock changed in more than one hash' }
./compiler/blood.exe pkg fetch
if ($LASTEXITCODE) { throw 'blood pkg fetch failed' }
