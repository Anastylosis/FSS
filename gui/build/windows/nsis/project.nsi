Unicode true

####
## Please note: Template replacements don't work in this file. They are provided with default defines like
## mentioned underneath.
## If the keyword is not defined, "wails_tools.nsh" will populate them.
## If they are defined here, "wails_tools.nsh" will not touch them. This allows you to use this project.nsi manually
## from outside of Wails for debugging and development of the installer.
## 
## For development first make a wails nsis build to populate the "wails_tools.nsh":
## > wails build --target windows/amd64 --nsis
## Then you can call makensis on this file with specifying the path to your binary:
## For a AMD64 only installer:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app.exe
## For a ARM64 only installer:
## > makensis -DARG_WAILS_ARM64_BINARY=..\..\bin\app.exe
## For a installer with both architectures:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app-amd64.exe -DARG_WAILS_ARM64_BINARY=..\..\bin\app-arm64.exe
####
## The following information is taken from the wails_tools.nsh file, but they can be overwritten here.
####
## !define INFO_PROJECTNAME    "my-project" # Default "fss-gui"
## !define INFO_COMPANYNAME    "My Company" # Default "Anastylosis"
## !define INFO_PRODUCTNAME    "My Product Name" # Default "FSS"
## !define INFO_PRODUCTVERSION "1.0.0"     # Default "0.1.0"
###
## !define PRODUCT_EXECUTABLE  "Application.exe"      # Default "${INFO_PROJECTNAME}.exe"
## !define UNINST_KEY_NAME     "UninstKeyInRegistry"  # Default "${INFO_COMPANYNAME}${INFO_PRODUCTNAME}"
####
## !define REQUEST_EXECUTION_LEVEL "admin"            # Default "admin"  see also https://nsis.sourceforge.io/Docs/Chapter4.html
## !define WAILS_INSTALL_SCOPE     "user"             # Default "machine" - set to "user" for per-user install ($LOCALAPPDATA) without UAC prompt
####
## Include the wails tools
####
!include "wails_tools.nsh"

# The version information for this two must consist of 4 parts
VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

# Enable HiDPI support. https://nsis.sourceforge.io/Reference/ManifestDPIAware
ManifestDPIAware true

!include "MUI.nsh"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
# !define MUI_WELCOMEFINISHPAGE_BITMAP "resources\leftimage.bmp" #Include this to add a bitmap on the left side of the Welcome Page. Must be a size of 164x314
!define MUI_FINISHPAGE_NOAUTOCLOSE # Wait on the INSTFILES page so the user can take a look into the details of the installation steps
!define MUI_ABORTWARNING # This will warn the user if they exit from the installer.

!insertmacro MUI_PAGE_WELCOME # Welcome to the installer page.
# !insertmacro MUI_PAGE_LICENSE "resources\eula.txt" # Adds a EULA page to the installer
!ifdef ARG_FSS_BINARY
    !define MUI_COMPONENTSPAGE_SMALLDESC
    !insertmacro MUI_PAGE_COMPONENTS # Lets the user leave fss out when they already have it.
!endif
!insertmacro MUI_PAGE_DIRECTORY # In which folder install page.
!insertmacro MUI_PAGE_INSTFILES # Installing page.
!insertmacro MUI_PAGE_FINISH # Finished installation page.

!insertmacro MUI_UNPAGE_INSTFILES # Uninstalling page

!insertmacro MUI_LANGUAGE "English" # Set the Language of the installer

## The following two statements can be used to sign the installer and the uninstaller. The path to the binaries are provided in %1
#!uninstfinalize 'signtool --file "%1"'
#!finalize 'signtool --file "%1"'

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\..\bin\${INFO_PROJECTNAME}-${ARCH}-installer.exe" # Name of the installer's file.
!if "${WAILS_INSTALL_SCOPE}" == "user"
    InstallDir "$LOCALAPPDATA\Programs\${INFO_PRODUCTNAME}"
!else
    InstallDir "$PROGRAMFILES64\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}"
!endif
ShowInstDetails show # This will always show the installation details.

!if "${WAILS_INSTALL_SCOPE}" == "user"
    !define UNINST_ROOT HKCU
!else
    !define UNINST_ROOT HKLM
!endif

Var OurFss  # the fss.exe an earlier run of this installer wrote, if it is still there
!ifdef ARG_FSS_BINARY
    Var PathFss # an fss.exe found in PATH
!endif

Section "FSS desktop app"
    SectionIn RO
    !insertmacro wails.setShellContext

    !insertmacro wails.webview2runtime

    SetOutPath $INSTDIR
    
    !insertmacro wails.files

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols
SectionEnd

# Release builds define the fss.exe to include. It sits next to the app, where the GUI
# looks for it first.
!ifdef ARG_FSS_BINARY
Section "fss, the program that does the work" SecFss
    SetOutPath $INSTDIR
    # An fss.exe this installer did not write is the user's own: use it, do not touch it.
    ${If} ${FileExists} "$INSTDIR\fss.exe"
    ${AndIf} $OurFss != "$INSTDIR\fss.exe"
        DetailPrint "Keeping the fss.exe that is already in this folder"
    ${Else}
        # ifnewer: fss updates itself, so the copy here may be newer than the one included.
        SetOverwrite ifnewer
        File "/oname=fss.exe" "${ARG_FSS_BINARY}"
        SetOverwrite on
        StrCpy $OurFss "$INSTDIR\fss.exe"
    ${EndIf}
SectionEnd
!endif

Section "-finish"
    !ifdef ARG_FSS_BINARY
        # Unticked on an upgrade: remove the copy the earlier version put here.
        ${IfNot} ${SectionIsSelected} ${SecFss}
        ${AndIf} $OurFss == "$INSTDIR\fss.exe"
            Delete "$INSTDIR\fss.exe"
            StrCpy $OurFss ""
        ${EndIf}
    !endif
    !insertmacro wails.writeUninstaller
    # Tells the uninstaller and the next version whether fss.exe is the installer's.
    ${If} $OurFss != "$INSTDIR\fss.exe"
        StrCpy $OurFss ""
    ${EndIf}
    WriteRegStr ${UNINST_ROOT} "${UNINST_KEY}" "FssPath" "$OurFss"
SectionEnd

!ifdef ARG_FSS_BINARY
LangString DescFss ${LANG_ENGLISH} "The app needs fss. Leave this ticked unless fss is already installed on this computer."
!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
    !insertmacro MUI_DESCRIPTION_TEXT ${SecFss} $(DescFss)
!insertmacro MUI_FUNCTION_DESCRIPTION_END
!endif

Function findOurFss
    SetRegView 64
    ClearErrors
    ReadRegStr $OurFss ${UNINST_ROOT} "${UNINST_KEY}" "FssPath"
    ${If} ${Errors}
        # Version 0.1.0 always installed fss.exe and did not record it.
        StrCpy $OurFss ""
        ReadRegStr $0 ${UNINST_ROOT} "${UNINST_KEY}" "DisplayVersion"
        ReadRegStr $1 ${UNINST_ROOT} "${UNINST_KEY}" "DisplayIcon"
        ${If} $0 == "0.1.0"
        ${AndIf} $1 != ""
            ${GetParent} "$1" $1
            StrCpy $OurFss "$1\fss.exe"
        ${EndIf}
    ${EndIf}
    ${IfNot} ${FileExists} "$OurFss"
        StrCpy $OurFss ""
    ${EndIf}
FunctionEnd

!ifdef ARG_FSS_BINARY
# Searches PATH only: SearchPath would also look beside the installer, in Downloads. PATH
# can be longer than an NSIS string, so it stays in a buffer.
Function findPathFss
    StrCpy $PathFss ""
    System::Alloc 65536
    Pop $0
    System::Call 'kernel32::GetEnvironmentVariableW(w "PATH", p r0, i 32767) i .r1'
    ${If} $1 > 0
        System::Call 'kernel32::SearchPathW(p r0, w "fss.exe", p 0, i ${NSIS_MAX_STRLEN}, w .r2, p 0) i .r3'
        ${If} $3 > 0
        ${AndIf} $3 < ${NSIS_MAX_STRLEN}
            StrCpy $PathFss $2
        ${EndIf}
    ${EndIf}
    System::Free $0
FunctionEnd
!endif

Function .onInit
    !insertmacro wails.checkArchitecture
    Call findOurFss
    !ifdef ARG_FSS_BINARY
        # An upgrade keeps what the earlier install had; otherwise an installed fss is enough.
        Call findPathFss
        ${If} $PathFss != ""
        ${AndIf} $PathFss != "$INSTDIR\fss.exe"
        ${AndIf} $OurFss == ""
            !insertmacro UnselectSection ${SecFss}
            SectionSetText ${SecFss} "fss (already installed)"
        ${EndIf}
    !endif
FunctionEnd

Section "uninstall" 
    !insertmacro wails.setShellContext

    # WebView2 data lives in the user's roaming profile, but the machine-wide shell
    # context points $AppData at ProgramData. The first path is the one the app sets
    # (bridge.WebviewDataPath); the second is where older versions kept it (the Wails
    # default). settings.json stays.
    SetShellVarContext current
    RMDir /r "$AppData\fss-gui\webview"
    RMDir /r "$AppData\${PRODUCT_EXECUTABLE}"
    !insertmacro wails.setShellContext

    # Only what the installer wrote: the user may have picked a shared folder.
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    SetRegView 64
    ReadRegStr $0 ${UNINST_ROOT} "${UNINST_KEY}" "FssPath"
    ${If} $0 == "$INSTDIR\fss.exe"
        Delete "$INSTDIR\fss.exe"
    ${EndIf}

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    !insertmacro wails.unassociateFiles
    !insertmacro wails.unassociateCustomProtocols

    !insertmacro wails.deleteUninstaller

    # No /r: removes the folder only when nothing else is in it.
    RMDir $INSTDIR
SectionEnd
