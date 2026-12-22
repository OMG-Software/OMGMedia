; The installer for Windows, which build-packages.sh makes with:
;   makensis -DVERSION=0.1.0 -DBUILD=57 -DFILES=folder -DOUT=setup.exe windows.nsi
;
; It installs for one user, so that it needs no administrator, apart from opening
; the firewall. Windows asks for permission for that, and it's fine to refuse.
; With /S, only Windows asks anything.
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
!define MUI_FINISHPAGE_TEXT "Start OMGMedia from the Start menu, and then open http://localhost:8080 in a browser.$\r$\n$\r$\nIf Windows asks whether it may use the network, allow private networks, so that TVs can find it."

; The rules are for this program only, and for private networks.
!define NETSH "$SYSDIR\netsh.exe advfirewall firewall"
!define RULE 'name="OMGMedia" program="$INSTDIR\omgmedia.exe"'
!define ALLOW 'add rule ${RULE} dir=in action=allow profile=private'

; Puts 0 in $0 if there are rules for OMGMedia.
!macro FindRules
  nsExec::Exec '${NETSH} show rule name="OMGMedia"'
  Pop $0
!macroend
; Puts nothing in $3 if the folder's name can be in a command. cmd puts something
; else in place of what's between two %, even within quotes. Whoever can change
; the settings of this user could otherwise add to what an administrator runs.
!macro CheckFolder
  !define ID ${__COUNTER__}
  StrCpy $2 0
  next_${ID}:
    StrCpy $3 "$INSTDIR" 1 $2 ; one letter
    IntOp $2 $2 + 1
    StrCmp $3 "%" done_${ID}
    StrCmp $3 '"' done_${ID}
    StrCmp $3 "" 0 next_${ID}
  done_${ID}:
  !undef ID
!macroend
; Runs commands as an administrator, once Windows has asked.
!macro AsAdministrator COMMANDS
  ExecShellWait "runas" "$SYSDIR\cmd.exe" '/d /s /c "${COMMANDS}"' SW_HIDE
!macroend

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
  File "${FILES}/docs/airplay.md"
  File "${FILES}/docs/backup.md"
  File "${FILES}/docs/container.md"
  File "${FILES}/docs/device-profiles.md"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; cmd /k keeps the window open, to show why it stopped.
  CreateDirectory "$SMPROGRAMS\OMGMedia"
  CreateShortcut "$SMPROGRAMS\OMGMedia\OMGMedia server.lnk" "$SYSDIR\cmd.exe" '/k ""$INSTDIR\omgmedia.exe""' "$INSTDIR\omgmedia.exe"
  WriteINIStr "$SMPROGRAMS\OMGMedia\Open OMGMedia.url" "InternetShortcut" "URL" "http://localhost:8080"
  CreateShortcut "$SMPROGRAMS\OMGMedia\Uninstall OMGMedia.lnk" "$INSTDIR\uninstall.exe"

  WriteRegStr HKCU "Software\OMGMedia" "Folder" "$INSTDIR"

  ; Ask only once for each folder, so that no is an answer, and an update doesn't
  ; open what someone has closed.
  ReadRegStr $1 HKCU "Software\OMGMedia" "Firewall"
  StrCmp $1 "$INSTDIR" firewall_done
    !insertmacro CheckFolder
    StrCmp $3 "" firewall_ask
      MessageBox MB_OK|MB_ICONINFORMATION "The folder's name has a % in it, so the firewall has to be opened by hand. Windows also asks when OMGMedia first starts." /SD IDOK
      Goto firewall_done
    firewall_ask:
    WriteRegStr HKCU "Software\OMGMedia" "Firewall" "$INSTDIR"
    MessageBox MB_YESNO|MB_ICONQUESTION "Should TVs, phones and other computers on private networks be able to reach OMGMedia?$\r$\n$\r$\nThis opens Windows' firewall for it, at TCP ports 8080 and 8200, and UDP ports 1900, 5353 and 8200. Windows asks for permission next." /SD IDYES IDNO firewall_done
    DetailPrint "Opening the firewall"
    !insertmacro AsAdministrator '${NETSH} ${ALLOW} protocol=TCP localport=8080,8200 & ${NETSH} ${ALLOW} protocol=UDP localport=1900,5353,8200'
    !insertmacro FindRules
    StrCmp $0 0 +2
      DetailPrint "The firewall wasn't opened. Windows asks again when OMGMedia starts."
  firewall_done:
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
  !insertmacro FindRules
  StrCmp $0 0 0 firewall_closed
    !insertmacro CheckFolder
    StrCmp $3 "" 0 firewall_closed
      !insertmacro AsAdministrator '${NETSH} delete rule ${RULE}'
  firewall_closed:
  Delete "$INSTDIR\README.md"
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\THIRD-PARTY-LICENSES.txt"
  Delete "$INSTDIR\docs\airplay.md"
  Delete "$INSTDIR\docs\backup.md"
  Delete "$INSTDIR\docs\container.md"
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
