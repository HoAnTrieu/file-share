@echo off
setlocal EnableExtensions
cd /d "%~dp0"

if not defined VERSION for /f "delims=" %%V in ('powershell -NoProfile -Command "Get-Date -Format yyyyMMdd"') do set "VERSION=%%V"
if not defined VERSION set "VERSION=dev"
echo %VERSION%| findstr /R /C:"^[0-9A-Za-z._-][0-9A-Za-z._-]*$" >nul
if errorlevel 1 (
  echo ERROR: VERSION may only contain letters, digits, dot, dash and underscore.
  goto :fail
)

echo Building TRANSFER.EXE %VERSION% ...
set "CGO_ENABLED=0"
call build.bat
if errorlevel 1 (
  echo ERROR: build failed. Close transfer.exe if it is running from this folder.
  goto :fail
)

set "DIST=%~dp0dist"
set "STAGE=%DIST%\staging"
set "ZIP=%DIST%\TRANSFER-EXE-%VERSION%-win64.zip"
if not exist "%DIST%" mkdir "%DIST%"
if exist "%STAGE%" rmdir /s /q "%STAGE%"
mkdir "%STAGE%"
if not exist "%STAGE%" (
  echo ERROR: could not create "%STAGE%".
  goto :fail
)

copy /Y "transfer.exe" "%STAGE%\transfer.exe" >nul
copy /Y "packaging\install.bat" "%STAGE%\install.bat" >nul
copy /Y "packaging\uninstall.bat" "%STAGE%\uninstall.bat" >nul
copy /Y "packaging\start.bat" "%STAGE%\start.bat" >nul
copy /Y "packaging\README.txt" "%STAGE%\README.txt" >nul
copy /Y "LICENSE" "%STAGE%\LICENSE" >nul
copy /Y "web\fonts\LICENSE.txt" "%STAGE%\FONT-LICENSE.txt" >nul
if not exist "%STAGE%\transfer.exe" goto :fail
if not exist "%STAGE%\install.bat" goto :fail
if not exist "%STAGE%\uninstall.bat" goto :fail
if not exist "%STAGE%\start.bat" goto :fail
if not exist "%STAGE%\README.txt" goto :fail
if not exist "%STAGE%\LICENSE" goto :fail
if not exist "%STAGE%\FONT-LICENSE.txt" goto :fail

set "HASHFILE=%STAGE%\transfer.exe"
set "HASH="
for /f "delims=" %%H in ('powershell -NoProfile -Command "(Get-FileHash -LiteralPath $env:HASHFILE -Algorithm SHA256).Hash.ToLower()"') do set "HASH=%%H"
if not defined HASH (
  echo ERROR: could not hash transfer.exe.
  goto :fail
)
> "%STAGE%\SHA256SUMS.txt" echo %HASH%  transfer.exe
echo SHA256 transfer.exe: %HASH%

if exist "%ZIP%" del /q "%ZIP%"
set "STAGE=%STAGE%"
set "ZIP=%ZIP%"
powershell -NoProfile -ExecutionPolicy Bypass -Command "Compress-Archive -Path (Join-Path $env:STAGE '*') -DestinationPath $env:ZIP -CompressionLevel Optimal -Force"
if errorlevel 1 (
  echo ERROR: could not create the zip.
  goto :fail
)

rem Only the package files are allowed. This fails on source, tests,
rem screenshots, understand/, .git, transfer.port, data, .env or Docker files.
set "ZIPFILE=%ZIP%"
powershell -NoProfile -ExecutionPolicy Bypass -Command "$allowed=@('transfer.exe','install.bat','uninstall.bat','start.bat','README.txt','LICENSE','FONT-LICENSE.txt','SHA256SUMS.txt'); Add-Type -AssemblyName System.IO.Compression.FileSystem; $z=[IO.Compression.ZipFile]::OpenRead($env:ZIPFILE); $names=@(); foreach($e in $z.Entries){ $n=$e.FullName -replace '\\','/'; $n=$n -replace '^\./',''; if($n.EndsWith('/')){continue}; $names+=$n }; $z.Dispose(); Write-Host 'ZIP contents:'; $names | Sort-Object | ForEach-Object { Write-Host ('  ' + $_) }; $bad=@($names | Where-Object { $allowed -notcontains $_ }); if($bad.Count -gt 0){ Write-Host 'FORBIDDEN ENTRIES:'; $bad | ForEach-Object { Write-Host ('  ' + $_) }; exit 1 } else { Write-Host 'ZIP OK: only allowed files' }"
if errorlevel 1 (
  echo ERROR: package contains files that are not allowed.
  goto :fail
)

set "ZIPHASH="
for /f "delims=" %%H in ('powershell -NoProfile -Command "(Get-FileHash -LiteralPath $env:ZIPFILE -Algorithm SHA256).Hash.ToLower()"') do set "ZIPHASH=%%H"
for %%A in ("%ZIP%") do set "ZIPSIZE=%%~zA"

echo.
echo Package: "%ZIP%"
echo Size:    %ZIPSIZE% bytes
echo SHA256:  %ZIPHASH%
echo.
echo SHA256SUMS.txt:
type "%STAGE%\SHA256SUMS.txt"
rmdir /s /q "%STAGE%"
exit /b 0

:fail
echo.
echo PACKAGING FAILED.
pause
exit /b 1
