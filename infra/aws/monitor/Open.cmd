@echo off
setlocal
set "PY=%LOCALAPPDATA%\TransferMonitor\venv\Scripts\pythonw.exe"
if not exist "%PY%" (
  echo See README.md for setup.
  pause
  exit /b 1
)
start "" "%PY%" -B "%~dp0monitor.py"
