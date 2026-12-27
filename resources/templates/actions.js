// Custom actions of the installer, used in product.wxs. Session is the installation, see
// https://learn.microsoft.com/en-us/windows/win32/msi/session-object

// warn shows a message, or only logs it in a silent install. It returns the button chosen.
function warn(text, buttons) {
    var INSTALLMESSAGE_WARNING = 0x02000000;
    var record = Session.Installer.CreateRecord(0);
    record.StringData(0) = text;
    return Session.Message(INSTALLMESSAGE_WARNING + buttons, record);
}

function closeRunning() {
    var MB_ABORTRETRYIGNORE = 2, IDABORT = 3, IDRETRY = 4;
    var SUCCESS = 1, CANCEL = 2;
    // what taskkill returns if there is a copy which it isn't allowed to end
    var DENIED = 1;

    try {
        var shell = new ActiveXObject("WScript.Shell");
        while (shell.Run("%SystemRoot%\\System32\\taskkill.exe /F /IM winssh-pageant.exe", 0, true) == DENIED) {
            var answer = warn("WinSSH-Pageant is running, and the installer isn't allowed to close it. It was probably started as administrator.\r\n\r\n" +
                "End winssh-pageant.exe in Task Manager and choose Retry. If you choose Ignore, that copy keeps running until you sign out.", MB_ABORTRETRYIGNORE);
            if (answer == IDABORT) {
                return CANCEL;
            }
            if (answer != IDRETRY) {
                break;
            }
        }
    } catch (e) {
        // Windows Installer deals with files in use itself, only less clearly
    }
    return SUCCESS;
}

// launch has the desktop's Explorer start WinSSH-Pageant. Explorer runs as the signed-in user and isn't
// elevated, while the installer can be. WiX 4 has WixUnelevatedShellExec for this, WiX 3 doesn't.
function launch() {
    var SWC_DESKTOP = 8, SWFO_NEEDDISPATCH = 1;
    try {
        var desktop = new ActiveXObject("Shell.Application").Windows().FindWindowSW(0, 0, SWC_DESKTOP, 0, SWFO_NEEDDISPATCH);
        desktop.Document.Application.ShellExecute(Session.Property("INSTALLDIR") + "winssh-pageant.exe");
    } catch (e) {
        warn("WinSSH-Pageant is installed, but couldn't be started without administrator rights. It will start the next time you sign in.", 0);
    }
}
