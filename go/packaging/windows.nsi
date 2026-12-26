; Per-user installer; no administrator rights needed.
; makensis -DVERSION=1.2.3 -DEXE=..\dist\lanehaul-windows-amd64.exe -DOUT=..\dist\setup.exe [-DWEBVIEW=setup file] windows.nsi
Unicode true
!include MUI2.nsh
!define NAME "Lanehaul"
!define UNINST "Software\Microsoft\Windows\CurrentVersion\Uninstall\Lanehaul"
Name "${NAME}"
OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\Lanehaul"
RequestExecutionLevel user
SetCompressor /SOLID lzma
!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_FINISHPAGE_RUN "$INSTDIR\lanehaul.exe"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Section
  SetOutPath "$INSTDIR"
  retry:
  ClearErrors
  File /oname=lanehaul.exe "${EXE}"
  IfErrors 0 copied
    MessageBox MB_RETRYCANCEL "Lanehaul is running. Quit it from its tray icon, then retry." /SD IDCANCEL IDRETRY retry
    Abort
  copied:
  File /oname=LICENSE.txt "..\..\LICENSE"
  File "..\THIRD_PARTY.txt"
  CreateShortcut "$SMPROGRAMS\${NAME}.lnk" "$INSTDIR\lanehaul.exe"
  WriteUninstaller "$INSTDIR\uninstall.exe"
  WriteRegStr HKCU "${UNINST}" "DisplayName" "${NAME}"
  WriteRegStr HKCU "${UNINST}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST}" "DisplayIcon" "$INSTDIR\lanehaul.exe"
  WriteRegStr HKCU "${UNINST}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegDWORD HKCU "${UNINST}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST}" "NoRepair" 1
!ifdef WEBVIEW
  ; Windows 11 has the WebView2 runtime; older systems may not.
  ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}" "pv"
  ReadRegStr $1 HKCU "Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}" "pv"
  StrCmp "$0$1" "" 0 haswebview
    DetailPrint "Installing the Microsoft WebView2 runtime"
    File "/oname=$PLUGINSDIR\webview2.exe" "${WEBVIEW}"
    ExecWait '"$PLUGINSDIR\webview2.exe" /silent /install'
  haswebview:
!endif
SectionEnd

Section Uninstall
  Delete "$INSTDIR\lanehaul.exe"
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\THIRD_PARTY.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\${NAME}.lnk"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "lanehaul"
  DeleteRegKey HKCU "${UNINST}"
SectionEnd

Function .onInit
  InitPluginsDir
FunctionEnd
