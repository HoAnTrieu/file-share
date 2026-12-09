@echo off
setlocal EnableExtensions
cd /d "%~dp0"

rem ---------------------------------------------------------------
rem Self-elevate. The elevated process starts this file again.
rem ---------------------------------------------------------------
net session >nul 2>&1
if errorlevel 1 (
  echo Requesting administrator privileges...
  set "SELF=%~f0"
  powershell -NoProfile -ExecutionPolicy Bypass -Command "Start-Process -FilePath $env:SELF -Verb RunAs"
  exit /b
)

set "INSTALL_DIR=%ProgramFiles%\TransferExe"
set "DATA_ROOT=%ProgramData%\TransferExe"
set "DATA_DIR=%DATA_ROOT%\data"
set "TARGET=%INSTALL_DIR%\transfer.exe"

if not exist "%~dp0transfer.exe" (
  echo ERROR: transfer.exe was not found next to install.bat.
  goto :fail
)

rem ---------------------------------------------------------------
rem Port. On upgrade the saved port is the default, so Enter keeps it.
rem ---------------------------------------------------------------
set "DEFPORT=8080"
if exist "%INSTALL_DIR%\transfer.port" (
  set /p DEFPORT=<"%INSTALL_DIR%\transfer.port"
)
call :validport "%DEFPORT%"
if errorlevel 1 (
  set "DEFPORT=8080"
) else (
  set "DEFPORT=%PORT%"
)

:askport
set "PORT=%DEFPORT%"
set /p "PORT=Port [%DEFPORT%]: "
if not defined PORT set "PORT=%DEFPORT%"
call :validport "%PORT%"
if errorlevel 1 (
  echo Invalid port. Enter a whole number from 1024 to 65535.
  goto :askport
)

set "STARTUP=N"
set /p "STARTUP=Start TRANSFER.EXE when I sign in? [y/N]: "
if not defined STARTUP set "STARTUP=N"

echo.
echo Installing to "%INSTALL_DIR%" ...
if not exist "%INSTALL_DIR%" mkdir "%INSTALL_DIR%"
if not exist "%INSTALL_DIR%" (
  echo ERROR: could not create "%INSTALL_DIR%".
  goto :fail
)
if not exist "%DATA_DIR%" mkdir "%DATA_DIR%"
if not exist "%DATA_DIR%" (
  echo ERROR: could not create "%DATA_DIR%".
  goto :fail
)

rem The app runs as the signed-in user, not as the installer.
icacls "%DATA_ROOT%" /grant "*S-1-5-32-545:(OI)(CI)M" >nul 2>&1

rem Stop only the copy installed here, never a portable copy elsewhere.
powershell -NoProfile -ExecutionPolicy Bypass -Command "Get-Process transfer -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -eq $env:TARGET } catch { $false } } | Stop-Process -Force -ErrorAction SilentlyContinue"

if /I not "%~dp0transfer.exe"=="%TARGET%" (
  call :copyexe
  if errorlevel 1 goto :fail
)

call :copydiff "%~dp0install.bat" "%INSTALL_DIR%\install.bat"
call :copydiff "%~dp0uninstall.bat" "%INSTALL_DIR%\uninstall.bat"
call :copydiff "%~dp0start.bat" "%INSTALL_DIR%\start.bat"
call :copydiff "%~dp0README.txt" "%INSTALL_DIR%\README.txt"
call :copydiff "%~dp0LICENSE" "%INSTALL_DIR%\LICENSE"
call :copydiff "%~dp0FONT-LICENSE.txt" "%INSTALL_DIR%\FONT-LICENSE.txt"
call :copydiff "%~dp0SHA256SUMS.txt" "%INSTALL_DIR%\SHA256SUMS.txt"

> "%INSTALL_DIR%\transfer.port" echo %PORT%
icacls "%INSTALL_DIR%\transfer.port" /grant "*S-1-5-32-545:M" >nul 2>&1

rem Used by start.bat to tell an installed copy from a portable unzip.
> "%DATA_ROOT%\install.dir" echo %INSTALL_DIR%\

rem ---------------------------------------------------------------
rem Firewall: replace any old rule, Private profile only.
rem ---------------------------------------------------------------
netsh advfirewall firewall delete rule name="TRANSFER.EXE" >nul 2>&1
netsh advfirewall firewall add rule name="TRANSFER.EXE" dir=in action=allow protocol=TCP localport=%PORT% profile=private >nul
if errorlevel 1 (
  echo ERROR: could not add the Windows Firewall rule "TRANSFER.EXE".
  goto :fail
)

rem ---------------------------------------------------------------
rem Shortcuts. The app is a GUI executable, so launching it directly
rem from the shortcut never opens a console window.
rem ---------------------------------------------------------------
set "ARGS=--data "%DATA_DIR%""
set "WORKDIR=%INSTALL_DIR%"
set "ICON=%TARGET%,0"
powershell -NoProfile -ExecutionPolicy Bypass -Command "$w=New-Object -ComObject WScript.Shell; $t=$env:TARGET; $a=$env:ARGS; $wd=$env:WORKDIR; $ic=$env:ICON; foreach($d in @([Environment]::GetFolderPath('Desktop'),[Environment]::GetFolderPath('Programs'))){ $s=$w.CreateShortcut((Join-Path $d 'TRANSFER.EXE.lnk')); $s.TargetPath=$t; $s.Arguments=$a; $s.WorkingDirectory=$wd; $s.IconLocation=$ic; $s.Save() }"
if errorlevel 1 echo WARNING: could not create the Desktop/Start Menu shortcuts.

if /I "%STARTUP%"=="Y" (
  powershell -NoProfile -ExecutionPolicy Bypass -Command "$w=New-Object -ComObject WScript.Shell; $d=[Environment]::GetFolderPath('Startup'); $s=$w.CreateShortcut((Join-Path $d 'TRANSFER.EXE.lnk')); $s.TargetPath=$env:TARGET; $s.Arguments=$env:ARGS; $s.WorkingDirectory=$env:WORKDIR; $s.IconLocation=$env:ICON; $s.Save()"
) else (
  powershell -NoProfile -ExecutionPolicy Bypass -Command "Remove-Item -LiteralPath (Join-Path ([Environment]::GetFolderPath('Startup')) 'TRANSFER.EXE.lnk') -ErrorAction SilentlyContinue"
)

rem ---------------------------------------------------------------
rem LAN URL. Prefer the interface that owns the default route.
rem ---------------------------------------------------------------
set "LANIP="
for /f "usebackq delims=" %%i in (`powershell -NoProfile -Command "$c=Get-NetIPConfiguration | Where-Object { $_.IPv4DefaultGateway -ne $null -and $_.NetAdapter.Status -eq 'Up' } | Select-Object -First 1; if($c){$c.IPv4Address.IPAddress}"`) do set "LANIP=%%i"
if not defined LANIP set "LANIP=127.0.0.1"

echo.
echo Installed TRANSFER.EXE.
echo   Program: "%INSTALL_DIR%"
echo   Data:    "%DATA_DIR%"
echo   Port:    %PORT%
echo   URL:     http://%LANIP%:%PORT%
echo.
echo The firewall rule is for the Private profile. If this network is
echo marked Public, set it to Private for other devices to connect.
echo.
set "LAUNCH=N"
set /p "LAUNCH=Launch TRANSFER.EXE now? [y/N]: "
if /I "%LAUNCH%"=="Y" (
  start "" "%TARGET%" --data "%DATA_DIR%"
)
echo Done.
exit /b 0

rem ---------------------------------------------------------------
rem Helpers
rem ---------------------------------------------------------------
:validport
set "PV=%~1"
set "PN="
for /f "usebackq delims=" %%n in (`powershell -NoProfile -Command "$n=0; if([int]::TryParse($env:PV,[ref]$n) -and $n -ge 1024 -and $n -le 65535){$n}"`) do set "PN=%%n"
if not defined PN exit /b 1
set "PORT=%PN%"
exit /b 0

:copyexe
for /l %%i in (1,1,15) do (
  copy /Y "%~dp0transfer.exe" "%TARGET%" >nul 2>&1
  if not errorlevel 1 exit /b 0
  ping -n 2 127.0.0.1 >nul
)
echo ERROR: could not replace "%TARGET%". Close TRANSFER.EXE and try again.
exit /b 1

:copydiff
if /I "%~1"=="%~2" exit /b 0
copy /Y "%~1" "%~2" >nul 2>&1
if errorlevel 1 echo WARNING: could not copy "%~1".
exit /b 0

:fail
echo.
echo Installation failed. No changes after this message were applied.
pause
exit /b 1
