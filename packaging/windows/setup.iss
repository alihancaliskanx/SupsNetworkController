#ifndef AppVersion
  #define AppVersion "0.1.0"
#endif
#ifndef Arch
  #define Arch "x64"
#endif
#ifndef DistDir
  #define DistDir "..\..\dist\x64"
#endif
#ifndef OutDir
  #define OutDir "..\..\release"
#endif

[Setup]
AppId={{8F6A2E31-4B9D-4C2A-9F1E-7A4D5C8E1B20}
AppName=SupsNetworkController
AppVersion={#AppVersion}
AppPublisher=sups
DefaultDirName={autopf}\SupsNetworkController
DefaultGroupName=SupsNetworkController
OutputDir={#OutDir}
OutputBaseFilename=SupsNetworkController-{#AppVersion}-windows-{#Arch}-setup
SetupIconFile={#DistDir}\app.ico
UninstallDisplayIcon={app}\app.ico
Compression=lzma2/max
SolidCompression=yes
PrivilegesRequired=admin
WizardStyle=modern
#if Arch == "x64"
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#elif Arch == "arm64"
ArchitecturesAllowed=arm64
ArchitecturesInstallIn64BitMode=arm64
#endif

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; GroupDescription: "Additional tasks:"
Name: "autostart"; Description: "Start tray icon automatically at Windows login"; GroupDescription: "Additional tasks:"

[Files]
Source: "{#DistDir}\SupsNetworkController.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\SupsNetworkController-tray.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\sing-box.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\wintun.dll"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\app.ico"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\Sups Network Controller"; Filename: "{app}\SupsNetworkController-tray.exe"; Parameters: "--open"; IconFilename: "{app}\app.ico"
Name: "{group}\Uninstall Sups Network Controller"; Filename: "{uninstallexe}"
Name: "{autodesktop}\Sups Network Controller"; Filename: "{app}\SupsNetworkController-tray.exe"; Parameters: "--open"; IconFilename: "{app}\app.ico"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "SupsNetworkController"; ValueData: """{app}\SupsNetworkController-tray.exe"""; Flags: uninsdeletevalue; Tasks: autostart

[Run]
Filename: "{app}\SupsNetworkController.exe"; Parameters: "service uninstall"; Flags: runhidden waituntilterminated; StatusMsg: "Refreshing Windows service..."
Filename: "{app}\SupsNetworkController.exe"; Parameters: "service install"; Flags: runhidden waituntilterminated; StatusMsg: "Installing and starting Windows service..."
Filename: "{app}\SupsNetworkController-tray.exe"; Parameters: "--open"; Description: "Launch Sups Network Controller"; Flags: nowait postinstall skipifsilent

[UninstallRun]
Filename: "taskkill.exe"; Parameters: "/F /IM SupsNetworkController-tray.exe"; Flags: runhidden waituntilterminated; RunOnceId: "KillTray"
Filename: "{app}\SupsNetworkController.exe"; Parameters: "service uninstall"; Flags: runhidden waituntilterminated; RunOnceId: "UninstallSvc"
