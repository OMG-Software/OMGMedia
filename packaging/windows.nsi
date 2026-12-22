; The installer for Windows, which build-packages.sh makes with:
;   makensis -DVERSION=0.1.0 -DBUILD=57 -DFILES=folder -DOUT=setup.exe windows.nsi
;
; It installs for one user, so that it needs no administrator. With /S, it asks
; nothing.
Unicode true
!include "MUI2.nsh"

Name "OMGMedia"
OutFile "${OUT}"
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\OMGMedia"
InstallDirRegKey HKCU "Software\OMGMedia" "Folder"
SetCompressor /SOLID lzma

VIProductVersion "${VERSION}.${BUILD}"
VIAddVersionKey "ProductName" "OMGMedia"
VIAddVersionKey "ProductVersion" "${VERSION}-${BUILD}"
VIAddVersionKey "FileVersion" "${VERSION}-${BUILD}"
VIAddVersionKey "FileDescription" "OMGMedia installer"
VIAddVersionKey "CompanyName" "OMG Software"
VIAddVersionKey "LegalCopyright" "GPLv3"

!define UNINSTALL "Software\Microsoft\Windows\CurrentVersion\Uninstall\OMGMedia"
!define MUI_FINISHPAGE_TEXT "Start OMGMedia from the Start menu, and then open http://localhost:8080 in a browser.$\r$\n$\r$\nWindows asks whether it may use the network. Allow private networks, so that TVs can find it."

!insertmacro MUI_PAGE_LICENSE "${FILES}/LICENSE.txt"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Section
  SetOutPath "$INSTDIR"
  ; Windows doesn't let a program be replaced while it's running.
  SetOverwrite try
  ClearErrors
  File "${FILES}/omgmedia.exe"
  IfErrors 0 +4
    MessageBox MB_OK|MB_ICONSTOP "OMGMedia can't be replaced while it's running. Close it, and then run this again." /SD IDOK
    SetErrorLevel 2
    Abort
  SetOverwrite on
  File "${FILES}/README.md"
  File "${FILES}/LICENSE.txt"
  File "${FILES}/THIRD-PARTY-LICENSES.txt"
  SetOutPath "$INSTDIR\docs"
  File "${FILES}/docs/device-profiles.md"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; cmd /k keeps the window open, to show why it stopped.
  CreateDirectory "$SMPROGRAMS\OMGMedia"
  CreateShortcut "$SMPROGRAMS\OMGMedia\OMGMedia server.lnk" "$SYSDIR\cmd.exe" '/k ""$INSTDIR\omgmedia.exe""' "$INSTDIR\omgmedia.exe"
  WriteINIStr "$SMPROGRAMS\OMGMedia\Open OMGMedia.url" "InternetShortcut" "URL" "http://localhost:8080"
  CreateShortcut "$SMPROGRAMS\OMGMedia\Uninstall OMGMedia.lnk" "$INSTDIR\uninstall.exe"

  WriteRegStr HKCU "Software\OMGMedia" "Folder" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayName" "OMGMedia"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayVersion" "${VERSION}-${BUILD}"
  WriteRegStr HKCU "${UNINSTALL}" "Publisher" "OMG Software"
  WriteRegStr HKCU "${UNINSTALL}" "URLInfoAbout" "https://github.com/OMG-Software/OMGMedia"
  WriteRegStr HKCU "${UNINSTALL}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL}" "NoRepair" 1

  SearchPath $0 "ffmpeg.exe"
  StrCmp $0 "" 0 +2
    MessageBox MB_OK|MB_ICONINFORMATION "OMGMedia also needs ffmpeg, which isn't on this computer yet. To install it, open Terminal and type:$\r$\n$\r$\nwinget install Gyan.FFmpeg" /SD IDOK
SectionEnd

; Only what was installed. Accounts, edits and settings stay.
Section "Uninstall"
  ClearErrors
  Delete "$INSTDIR\omgmedia.exe"
  IfErrors 0 +4
    MessageBox MB_OK|MB_ICONSTOP "OMGMedia is still running. Close it, and then try again." /SD IDOK
    SetErrorLevel 2
    Abort
  Delete "$INSTDIR\README.md"
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\THIRD-PARTY-LICENSES.txt"
  Delete "$INSTDIR\docs\device-profiles.md"
  RMDir "$INSTDIR\docs"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\OMGMedia\OMGMedia server.lnk"
  Delete "$SMPROGRAMS\OMGMedia\Open OMGMedia.url"
  Delete "$SMPROGRAMS\OMGMedia\Uninstall OMGMedia.lnk"
  RMDir "$SMPROGRAMS\OMGMedia"
  DeleteRegKey HKCU "${UNINSTALL}"
  DeleteRegKey HKCU "Software\OMGMedia"
SectionEnd
