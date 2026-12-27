# Blue SOC Lite for Windows x64

For a private local evaluation with synthetic data. The ZIP contains the Lite server, web client and notices. It includes no Fleet agent or system collector. The server listens only on the local loopback interface. Other local processes can reach it. Never forward the port. Local evidence can contain sensitive, unencrypted information.

## Install and open

Use 64-bit Windows PowerShell 5.1 or PowerShell 7 as a standard user on Windows x64. Use a local NTFS volume. Use the ZIP and matching installer from the same kit. Compare each SHA-256 digest with a trusted copy before running either. A digest alone does not identify the publisher. If policy prevents scripts, use the reviewed PowerShell command from the repository or the browser demo. Do not weaken policy or system protection.

In a private offline kit the installer requires a local ZIP. Keep all
four files on a fixed drive without links. Verify the separate SHA-256 of
the manifest and its entries first. The offline command in
`one-command.txt` expects the current directory to contain the matching
ZIP. It has no download step. Public installers have separate pins.
Never substitute a ZIP from another revision.

From the folder containing the verified files, run

```powershell
.\install-windows.ps1 -Archive .\blue-soc-lite-windows-amd64.zip -Start
```

Open the exact address printed in the new Lite console. Select **Try the sample**. Expect eight events and three alerts. In **Cases**, compare the rules. Only e06 should remain. Save the regression and run it in **Tests**. Press **Ctrl+C** in the terminal to stop. Reopen with

```powershell
$Lite = Join-Path $env:LOCALAPPDATA 'BlueSOC-Lite'
& "$Lite\app\bluesoc.exe" start -home "$Lite\data"
```

Keep the data directory private. The application creates its own restricted directory and chooses an available port each time. If a fixed port is occupied, use `-port 0`. If your account cannot secure the directory, stop and choose a fresh local directory. Do not relax permissions.

## Back up, update or remove

The installer refuses to replace an existing installation. Stop Lite and keep the entire installation until you have checked a restored copy. Create a new backup name each time. This example uses the default data directory. Check the path first if you chose a different location.

```powershell
$Lite = Join-Path $env:LOCALAPPDATA 'BlueSOC-Lite'
& "$Lite\app\bluesoc.exe" backup -db "$Lite\data\evidence.db" -file "$Lite\data\backup-01.db"
```

For an update, rename the stopped installation to an unused private backup location. Install the verified new build without starting it. From the new installation, use `start -home` with a fresh data directory and `-restore` with the absolute path to your trusted backup. Confirm saved tests and notes before retiring the old copy. Roll back with the matching previous application and previous data. Never open newer data with an older program.

To uninstall, stop Lite and remove only the `app` folder inside the installation. Preserve `data` and your backups until you have verified recovery. No service, scheduled job, registry entry or startup shortcut is added.
