@echo off
setlocal
powershell.exe -NoLogo -NoProfile -ExecutionPolicy RemoteSigned -File "%~dp0build-dist.ps1" %*
exit /b %errorlevel%
