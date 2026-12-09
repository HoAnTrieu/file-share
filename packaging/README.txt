TRANSFER.EXE - single-file LAN transfer server
Install: right-click install.bat, choose Run as administrator, approve UAC.
Open: http://<LAN-IP>:<port> after install (port chosen during setup, default 8080).
Portable: run start.bat from this folder; data stays in .\data.
Change port: run install.bat again, or use the PORT box in the dashboard.
Firewall: install.bat adds inbound TCP for the Private profile only.
Data: %ProgramData%\TransferExe\data (installed) or .\data (portable).
Uninstall: run uninstall.bat as administrator; data is kept unless you choose to delete it.
License: see LICENSE and FONT-LICENSE.txt.
