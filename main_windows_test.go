package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ndbeals/winssh-pageant/internal/win"
)

var (
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole = kernel32.NewProc("CreatePseudoConsole")
	procClosePseudoConsole  = kernel32.NewProc("ClosePseudoConsole")
	procSendMessage         = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageW")
)

// buildPageant builds winssh-pageant the way releases are built, without a console of its own.
func buildPageant(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "winssh-pageant.exe")
	out, err := exec.Command("go", "build", "-ldflags=-H=windowsgui", "-o", exe, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

func pageantWindow() win.HWND {
	class, err := windows.UTF16PtrFromString("Pageant")
	if err != nil {
		panic(err)
	}
	return win.FindWindow(class, nil)
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for start := time.Now(); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > 20*time.Second {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// newConsole runs commandLine in a console of its own. The function returned closes that console,
// which does the same to the processes attached to it as closing a console window.
func newConsole(t *testing.T, commandLine string) (closeConsole func()) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var inRead, inWrite, outRead, outWrite, console windows.Handle
	check(windows.CreatePipe(&inRead, &inWrite, nil, 0))
	check(windows.CreatePipe(&outRead, &outWrite, nil, 0))
	size := uintptr(25<<16 | 80) // a COORD passed by value
	result, _, _ := procCreatePseudoConsole.Call(size, uintptr(inRead), uintptr(outWrite), 0,
		uintptr(unsafe.Pointer(&console)))
	if result != 0 {
		t.Fatalf("CreatePseudoConsole: %#x", result)
	}
	windows.CloseHandle(inRead)
	windows.CloseHandle(outWrite)
	output := os.NewFile(uintptr(outRead), "console output")
	go io.Copy(io.Discard, output)

	const pseudoConsoleAttribute = 0x00020016
	attributes, err := windows.NewProcThreadAttributeList(1)
	check(err)
	check(attributes.Update(pseudoConsoleAttribute, unsafe.Pointer(console), unsafe.Sizeof(console)))

	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	// no handles, so that ours aren't passed on in place of the console's
	startup.Flags = windows.STARTF_USESTDHANDLES
	command, err := windows.UTF16PtrFromString(commandLine)
	check(err)
	var process windows.ProcessInformation
	check(windows.CreateProcess(nil, command, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil,
		&startup.StartupInfo, &process))

	return func() {
		procClosePseudoConsole.Call(uintptr(console))
		attributes.Delete()
		windows.CloseHandle(process.Thread)
		windows.CloseHandle(process.Process)
		windows.CloseHandle(inWrite)
		output.Close()
	}
}

func TestClosingParentConsole(t *testing.T) {
	exe := buildPageant(t)

	tests := []struct {
		name     string
		args     string
		survives bool
	}{
		{"quiet", "", true},
		// --verbose attaches to the console, which also shows that the test can tell the difference
		{"verbose", " --verbose", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if pageantWindow() != 0 {
				t.Fatal("Pageant is already running")
			}
			closeConsole := newConsole(t, `cmd.exe /k start "" "`+exe+`"`+tt.args)

			waitFor(t, "the Pageant window", func() bool { return pageantWindow() != 0 })
			var pid uint32
			if _, err := windows.GetWindowThreadProcessId(windows.HWND(pageantWindow()), &pid); err != nil {
				t.Fatal(err)
			}
			process, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(process)
			defer func() {
				windows.TerminateProcess(process, 0)
				windows.WaitForSingleObject(process, 5000)
			}()

			closeConsole()

			event, err := windows.WaitForSingleObject(process, 5000)
			if err != nil {
				t.Fatal(err)
			}
			if survived := event == uint32(windows.WAIT_TIMEOUT); survived != tt.survives {
				t.Errorf("running after its parent's console closed = %v, want %v", survived, tt.survives)
			}
		})
	}
}

// Windows asks every program whether the session can end, and then tells them whether it does. Another
// program can cancel the shutdown in between, and winssh-pageant has to survive that.
func TestEndSession(t *testing.T) {
	const (
		queryEndSession = 0x11
		endSession      = 0x16
	)
	startPageant(t, buildPageant(t))
	window := windows.HWND(pageantWindow())
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, windowPID(t, window))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)

	steps := []struct {
		name            string
		message, wParam uintptr
		result          uintptr
		exits           bool
	}{
		{"asked to end the session", queryEndSession, 0, 1, false},
		{"session doesn't end", endSession, 0, 0, false},
		{"session ends", endSession, 1, 0, true},
	}
	for _, step := range steps {
		if result, _, _ := procSendMessage.Call(uintptr(window), step.message, step.wParam, 0); result != step.result {
			t.Errorf("%s: SendMessage = %d, want %d", step.name, result, step.result)
		}
		event, err := windows.WaitForSingleObject(process, 2000)
		if err != nil {
			t.Fatal(err)
		}
		if exited := event == windows.WAIT_OBJECT_0; exited != step.exits {
			t.Fatalf("%s: exited = %v, want %v", step.name, exited, step.exits)
		}
	}
}

// TestPuTTY logs in to a local SSH server with plink, which has no key of its own and so has to get
// one from winssh-pageant. It needs PLINK set to the path of plink.exe, an sshd on port 22 which
// accepts a key held by the Windows ssh-agent, and SSH_HOSTKEY set to that server's fingerprint.
// See .github/workflows/windows.yml.
func TestPuTTY(t *testing.T) {
	plink, hostkey := os.Getenv("PLINK"), os.Getenv("SSH_HOSTKEY")
	if plink == "" || hostkey == "" {
		t.Skip("PLINK and SSH_HOSTKEY are not set")
	}
	exe := buildPageant(t)

	tests := []struct {
		name string
		args []string
		// what the log of the request route used has to contain, and the other one's
		used, unused string
	}{
		{"named pipe", nil, "Pipe: request type 13,", "WM_COPYDATA:"},
		{"WM_COPYDATA", []string{"--no-pageant-pipe"}, "WM_COPYDATA: request type 13,", "Pipe:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := startPageant(t, exe, tt.args...)

			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			out, err := exec.CommandContext(ctx, plink, "-batch", "-v", "-agent", "-noshare", "-no-antispoof",
				"-hostkey", hostkey, "-l", os.Getenv("USERNAME"), "127.0.0.1", "echo remote-ok").CombinedOutput()
			t.Logf("plink:\n%s", out)
			t.Logf("winssh-pageant:\n%s", log())
			if err != nil || !strings.Contains(string(out), "remote-ok") {
				t.Fatalf("plink failed: %v", err)
			}

			if !strings.Contains(log(), tt.used) {
				t.Errorf("winssh-pageant log doesn't contain %q", tt.used)
			}
			if strings.Contains(log(), tt.unused) {
				t.Errorf("winssh-pageant log contains %q", tt.unused)
			}
		})
	}
}

// startPageant runs winssh-pageant --verbose until the test ends. The function returned reads its log.
func startPageant(t *testing.T, exe string, args ...string) (log func() string) {
	t.Helper()
	if pageantWindow() != 0 {
		t.Fatal("Pageant is already running")
	}

	file, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })

	cmd := exec.Command(exe, append([]string{"--verbose"}, args...)...)
	cmd.Stdout, cmd.Stderr = file, file
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})

	log = func() string {
		contents, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(contents)
	}
	waitFor(t, "winssh-pageant to start", func() bool {
		started := strings.Contains(log(), "Waiting for requests")
		// the pipe is set up alongside the window
		listening := strings.Contains(log(), "Listening on pageant pipe") || len(args) > 0
		return started && listening
	})
	return log
}
