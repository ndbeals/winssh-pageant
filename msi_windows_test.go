package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procMsiEnumRelatedProducts = windows.NewLazySystemDLL("msi.dll").NewProc("MsiEnumRelatedProductsW")

// TestMSI installs, upgrades and uninstalls the MSI silently. It replaces the winssh-pageant which is
// installed, so it only runs with MSI and OLD_MSI set to the paths of the MSI to test and one of an older
// version. It has to run elevated, and with the GOARCH of the MSIs, as that decides which Program Files they
// go to. See .github/workflows/windows.yml.
func TestMSI(t *testing.T) {
	msi, oldMSI := os.Getenv("MSI"), os.Getenv("OLD_MSI")
	if msi == "" || oldMSI == "" {
		t.Skip("MSI and OLD_MSI are not set")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("has to run elevated")
	}
	t.Cleanup(func() { uninstallAll(t) })

	programFiles := filepath.Join(knownFolder(t, windows.FOLDERID_ProgramFiles), "WinSSH-Pageant")
	defaultDir := filepath.Join(knownFolder(t, windows.FOLDERID_LocalAppData), "Programs", "WinSSH-Pageant")
	// ALLUSERS="" is what the dialogs do too for Program Files
	toProgramFiles := ` ALLUSERS="" INSTALLDIR="` + programFiles + `"`

	tests := []struct {
		name     string
		old, new string // properties, the old version isn't installed without any
		dir      string
	}{
		{"install", "", " ", defaultDir},
		{"install to Program Files", "", toProgramFiles, programFiles},
		{"upgrade", " ", " ", defaultDir},
		{"upgrade in Program Files", toProgramFiles, toProgramFiles, programFiles},
		{"upgrade from Program Files to the default folder", toProgramFiles, " ", defaultDir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uninstallAll(t)
			if tt.old != "" {
				msiexec(t, `/i "`+oldMSI+`"`+tt.old)
				// Older versions start elevated here. This also shows that the test can tell.
				if !pageantToken(t).IsElevated() {
					t.Error("the old version isn't running elevated")
				}
			}

			log := msiexec(t, `/i "`+msi+`"`+tt.new)
			checkInstalled(t, tt.dir, defaultDir, programFiles)
			checkRunning(t, log)

			uninstallAll(t)
			checkInstalled(t, "", defaultDir, programFiles)
			if pageantWindow() != 0 {
				t.Error("still running after uninstalling")
			}
		})
	}

	t.Run("LAUNCH_APP=0", func(t *testing.T) {
		uninstallAll(t)
		msiexec(t, `/i "`+msi+`" LAUNCH_APP=0`)
		checkInstalled(t, defaultDir, defaultDir, programFiles)
		time.Sleep(3 * time.Second)
		if pageantWindow() != 0 {
			t.Error("was started")
		}
	})
}

func knownFolder(t *testing.T, id *windows.KNOWNFOLDERID) string {
	t.Helper()
	path, err := windows.KnownFolderPath(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// msiexec runs msiexec silently and returns its log.
func msiexec(t *testing.T, args string) string {
	t.Helper()
	logFile := filepath.Join(t.TempDir(), "msi.log")
	cmd := exec.Command("msiexec.exe")
	// msiexec has its own way of quoting properties
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "msiexec.exe " + args + ` /qn /norestart /l*v "` + logFile + `"`}
	runErr := cmd.Run()

	contents, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("msiexec %s: %v, %v", args, runErr, err)
	}
	chars := make([]uint16, len(contents)/2)
	if err := binary.Read(bytes.NewReader(contents), binary.LittleEndian, chars); err != nil {
		t.Fatal(err)
	}
	log := string(utf16.Decode(chars))
	if runErr != nil {
		t.Fatalf("msiexec %s: %v\n%s", args, runErr, log)
	}
	return log
}

// installedProducts returns the product codes of every winssh-pageant installed for this user or for all users.
func installedProducts(t *testing.T) (products []string) {
	t.Helper()
	upgradeCode, err := windows.UTF16PtrFromString("{307F134F-BAE2-4610-9F8F-6A7C7DDB3980}")
	if err != nil {
		t.Fatal(err)
	}
	for i := uintptr(0); ; i++ {
		var product [39]uint16
		result, _, _ := procMsiEnumRelatedProducts.Call(uintptr(unsafe.Pointer(upgradeCode)), 0, i,
			uintptr(unsafe.Pointer(&product[0])))
		if syscall.Errno(result) == windows.ERROR_NO_MORE_ITEMS {
			return products
		}
		if result != 0 {
			t.Fatalf("MsiEnumRelatedProducts: %v", syscall.Errno(result))
		}
		products = append(products, windows.UTF16ToString(product[:]))
	}
}

func uninstallAll(t *testing.T) {
	t.Helper()
	for _, product := range installedProducts(t) {
		msiexec(t, "/x "+product)
	}
}

// checkInstalled checks that winssh-pageant is installed once, in dir, or not at all if dir is empty.
func checkInstalled(t *testing.T, dir string, dirs ...string) {
	t.Helper()
	want := 0
	if dir != "" {
		want = 1
	}

	if products := installedProducts(t); len(products) != want {
		t.Errorf("%d products installed, want %d", len(products), want)
	}
	for _, d := range dirs {
		exe := filepath.Join(d, "winssh-pageant.exe")
		if _, err := os.Stat(exe); (err == nil) != (d == dir) {
			t.Errorf("%s: %v", exe, err)
		}
	}

	var shortcuts []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Startup, windows.FOLDERID_CommonStartup} {
		found, err := filepath.Glob(filepath.Join(knownFolder(t, id), "WinSSH-Pageant*.lnk"))
		if err != nil {
			t.Fatal(err)
		}
		shortcuts = append(shortcuts, found...)
	}
	if len(shortcuts) != want {
		t.Errorf("startup shortcuts %q, want %d", shortcuts, want)
	}
	for _, shortcut := range shortcuts {
		target, err := exec.Command("powershell.exe", "-NoProfile", "-Command",
			"(New-Object -ComObject WScript.Shell).CreateShortcut('"+shortcut+"').TargetPath").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.TrimSpace(string(target)), filepath.Join(dir, "winssh-pageant.exe"); got != want {
			t.Errorf("startup shortcut starts %q, want %q", got, want)
		}
	}
}

// checkRunning checks that the desktop's Explorer started winssh-pageant, not the elevated installer. Without
// a desktop the installer shouldn't start it at all, but say so in its log.
func checkRunning(t *testing.T, log string) {
	t.Helper()
	desktop := windows.GetShellWindow()
	if desktop == 0 {
		time.Sleep(3 * time.Second)
		if pageantWindow() != 0 {
			t.Error("was started without a desktop")
		}
		if !strings.Contains(log, "couldn't be started without administrator rights") {
			t.Error("the installer didn't log that it couldn't start winssh-pageant")
		}
		return
	}

	elevated := pageantToken(t).IsElevated()
	if parent := parentPID(t, windowPID(t, windows.HWND(pageantWindow()))); parent != windowPID(t, desktop) {
		t.Errorf("started by process %d, not by the desktop's Explorer", parent)
	}
	if windowToken(t, desktop).IsElevated() {
		// GitHub's runners are like this
		t.Log("the desktop is elevated, so winssh-pageant is too")
	} else if elevated {
		t.Error("winssh-pageant is running elevated")
	}
}

// pageantToken waits for winssh-pageant to run and returns the token of its process.
func pageantToken(t *testing.T) windows.Token {
	t.Helper()
	waitFor(t, "winssh-pageant to start", func() bool { return pageantWindow() != 0 })
	return windowToken(t, windows.HWND(pageantWindow()))
}

func windowPID(t *testing.T, window windows.HWND) (pid uint32) {
	t.Helper()
	if _, err := windows.GetWindowThreadProcessId(window, &pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

func windowToken(t *testing.T, window windows.HWND) windows.Token {
	t.Helper()
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, windowPID(t, window))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { token.Close() })
	return token
}

func parentPID(t *testing.T, pid uint32) uint32 {
	t.Helper()
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == pid {
			return entry.ParentProcessID
		}
	}
	t.Fatalf("process %d: %v", pid, err)
	return 0
}
