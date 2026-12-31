//go:build windows
// +build windows

package pageant

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/ndbeals/winssh-pageant/internal/debug"
	"github.com/ndbeals/winssh-pageant/internal/security"
	"github.com/ndbeals/winssh-pageant/internal/win"
	"github.com/ndbeals/winssh-pageant/openssh"
)

var defaultHandlerFunc = func(p *Pageant, result []byte) ([]byte, error) {
	return openssh.QueryAgent(p.SSHAgentPipe, result)
}

func (p *Pageant) Run() {
	// Check if any application claiming to be a Pageant Window is already running
	if doesPageantWindowExist() {
		log.Println("This application is already running, exiting.")
		return
	}

	// Start a proxy/redirector for the pageant named pipes
	if p.pageantPipe {
		go p.pipeProxy()
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pageantWindow := p.createPageantWindow()
	if pageantWindow == 0 {
		log.Println(fmt.Errorf("CreateWindowEx failed: %v", win.GetLastError()))
		return
	}

	hglobal := win.GlobalAlloc(0, unsafe.Sizeof(win.MSG{}))
	//nolint:gosec
	msg := (*win.MSG)(unsafe.Pointer(hglobal))

	debug.Printf("Waiting for requests")

	// main message loop
	for win.GetMessage(msg, pageantWindow, 0, 0) > 0 {
		win.TranslateMessage(msg)
		win.DispatchMessage(msg)
	}

	// Explicitly release the global memory handle
	win.GlobalFree(hglobal)
}

const (
	// windows consts
	//revive:disable:var-naming,exported
	CRYPTPROTECTMEMORY_BLOCK_SIZE    = 16
	CRYPTPROTECTMEMORY_CROSS_PROCESS = 1
	FILE_MAP_ALL_ACCESS              = 0xf001f
	FILE_MAP_WRITE                   = 0x2

	// Pageant consts
	agentCopyDataID = 0x804e50ba
	wndClassName    = "Pageant"
)

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectMemory = crypt32.NewProc("CryptProtectMemory")

	modkernel32          = syscall.NewLazyDLL("kernel32.dll")
	procOpenFileMappingA = modkernel32.NewProc("OpenFileMappingA")
	wndClassNamePtr, _   = syscall.UTF16PtrFromString(wndClassName)
)

// copyDataStruct is used to pass data in the WM_COPYDATA message.
// We directly pass a pointer to our copyDataStruct type, be careful that it matches the Windows type exactly
type copyDataStruct struct {
	dwData uintptr
	cbData uint32
	lpData uintptr
}

func openFileMap(dwDesiredAccess, bInheritHandle uint32, mapNamePtr uintptr) (windows.Handle, error) {
	mapPtr, _, err := procOpenFileMappingA.Call(uintptr(dwDesiredAccess), uintptr(bInheritHandle), mapNamePtr)

	//Properly compare syscall.Errno to number, instead of naive (i18n-unaware) string comparison
	if err.(syscall.Errno) == windows.ERROR_SUCCESS {
		err = nil
	}
	return windows.Handle(mapPtr), err
}

func doesPageantWindowExist() bool {
	return win.FindWindow(wndClassNamePtr, nil) != 0
}

func (p *Pageant) registerPageantWindow(hInstance win.HINSTANCE) (atom win.ATOM) {
	var wc win.WNDCLASSEX
	wc.Style = 0

	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.LpfnWndProc = syscall.NewCallback(p.wndProc)
	wc.CbClsExtra = 0
	wc.CbWndExtra = 0
	wc.HInstance = hInstance
	wc.HIcon = win.LoadIcon(0, win.MAKEINTRESOURCE(win.IDI_APPLICATION))
	wc.HCursor = win.LoadCursor(0, win.MAKEINTRESOURCE(win.IDC_IBEAM))
	wc.HbrBackground = win.GetSysColorBrush(win.BLACK_BRUSH)
	wc.LpszMenuName = nil
	wc.LpszClassName = wndClassNamePtr
	wc.HIconSm = win.LoadIcon(0, win.MAKEINTRESOURCE(win.IDI_APPLICATION))

	return win.RegisterClassEx(&wc)
}

func (p *Pageant) createPageantWindow() win.HWND {
	inst := win.GetModuleHandle(nil)
	atom := p.registerPageantWindow(inst)
	if atom == 0 {
		log.Println(fmt.Errorf("RegisterClass failed: %d", win.GetLastError()))
		return 0
	}

	// CreateWindowEx
	pageantWindow := win.CreateWindowEx(
		win.WS_EX_APPWINDOW,
		wndClassNamePtr,
		wndClassNamePtr,
		0,
		0,
		0,
		0,
		0,
		0,
		0,
		inst,
		nil,
	)

	return pageantWindow
}

func (p *Pageant) wndProc(hWnd win.HWND, message uint32, wParam uintptr, lParam uintptr) uintptr {
	switch message {
	case win.WM_COPYDATA:
		{
			copyData := (*copyDataStruct)(unsafe.Pointer(lParam))
			if copyData.dwData != agentCopyDataID {
				return 0
			}

			fileMap, err := openFileMap(FILE_MAP_ALL_ACCESS, 0, copyData.lpData)
			if err != nil {
				log.Println(err)
				return 0
			}
			defer windows.CloseHandle(fileMap)

			// check security
			ourself, err := security.GetUserSID()
			if err != nil {
				log.Println(err)
				return 0
			}
			ourself2, err := security.GetDefaultSID()
			if err != nil {
				log.Println(err)
				return 0
			}
			mapOwner, err := security.GetHandleSID(fileMap)
			if err != nil {
				log.Println(err)
				return 0
			}
			if !windows.EqualSid(mapOwner, ourself) && !windows.EqualSid(mapOwner, ourself2) {
				log.Printf("WM_COPYDATA: ignoring shared memory owned by %s", mapOwner)
				return 0
			}

			// Passed security checks, copy data
			sharedMemory, err := windows.MapViewOfFile(fileMap, FILE_MAP_WRITE, 0, 0, 0)
			if err != nil {
				log.Println(err)
				return 0
			}
			defer windows.UnmapViewOfFile(sharedMemory)

			// The client created the shared memory, so find out how much of it there is
			size, err := viewSize(sharedMemory)
			if err != nil {
				log.Println(err)
				return 0
			}
			view := unsafe.Slice((*byte)(unsafe.Pointer(sharedMemory)), size)

			request, err := viewRequest(view)
			if err != nil {
				log.Printf("WM_COPYDATA: %v", err)
				return 0
			}
			debug.Printf("WM_COPYDATA: request %s, shared memory %d bytes", debug.Message(request), size)

			// Query the windows OpenSSH agent via the windows named pipe
			result, err := p.handleResponsively(request)
			if err != nil {
				log.Printf("Error in PageantRequestHandler: %+v\n", err)
				return 0
			}
			debug.Printf("WM_COPYDATA: reply %s", debug.Message(result))
			if !writeViewReply(view, result) {
				log.Printf("WM_COPYDATA: %d byte reply doesn't fit in %d bytes of shared memory, sent a failure",
					len(result), size)
			}

			return 1
		}
	case win.WM_DESTROY, win.WM_CLOSE, win.WM_QUIT:
		{ // Handle process sigterms etc
			win.PostQuitMessage(0)
			return 0
		}
	case win.WM_ENDSESSION:
		{ // wParam is 0 if the shutdown or sign-out was cancelled, then keep running
			if wParam != 0 {
				win.PostQuitMessage(0)
			}
			return 0
		}
	}

	return win.DefWindowProc(hWnd, message, wParam, lParam)
}

// Windows fails messages which are nested more than about 30 deep. Past this many requests the others
// wait for their turn instead.
const maxNestedRequests = 10

var (
	// Both are only used by the thread of the window.
	nestedRequests int
	// not on the stack because that can move while PeekMessage calls wndProc
	peekedMsg win.MSG
)

// handleResponsively calls the request handler, and lets the window answer other messages until it is done.
// The agent can take a minute if it asks the user something, and Windows and other programs send messages
// to every window and wait for the answer, so they would all hang for as long.
// Requests which come in meanwhile are handled inside this call, so it also takes until those are done.
func (p *Pageant) handleResponsively(request []byte) (result []byte, err error) {
	done, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(done)

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer windows.SetEvent(done)
		result, err = p.PageantRequestHandler(p, request)
	}()

	nestedRequests++
	defer func() { nestedRequests-- }()
	for nestedRequests < maxNestedRequests &&
		win.MsgWaitForObject(done, win.QS_SENDMESSAGE, win.MWMO_INPUTAVAILABLE) == windows.WAIT_OBJECT_0+1 {
		win.PeekMessage(&peekedMsg, 0, 0, 0, win.PM_NOREMOVE|win.PM_QS_SENDMESSAGE)
	}
	// request is in shared memory, which has to stay mapped until the handler returns
	<-finished
	return result, err
}

func capiObfuscateString(realname string) string {
	cryptlen := len(realname) + 1
	cryptlen += CRYPTPROTECTMEMORY_BLOCK_SIZE - 1
	cryptlen /= CRYPTPROTECTMEMORY_BLOCK_SIZE
	cryptlen *= CRYPTPROTECTMEMORY_BLOCK_SIZE

	cryptdata := make([]byte, cryptlen)
	copy(cryptdata, realname)

	pDataIn := uintptr(unsafe.Pointer(&cryptdata[0]))
	cbDataIn := uintptr(cryptlen)
	dwFlags := uintptr(CRYPTPROTECTMEMORY_CROSS_PROCESS)

	//revive:disable:unhandled-error  - pageant ignores errors
	procCryptProtectMemory.Call(pDataIn, cbDataIn, dwFlags)

	return capiStringHash(cryptdata)
}

// listenPageantPipe creates the named pipe where PuTTY looks for Pageant.
func listenPageantPipe() (net.Listener, error) {
	username, err := pipeUsername()
	if err != nil {
		return nil, err
	}
	sid, err := security.GetUserSID()
	if err != nil {
		return nil, err
	}

	return winio.ListenPipe(pipeName(username, capiObfuscateString(wndClassName)), &winio.PipeConfig{
		// Access for this user only. PuTTY also insists that this user owns the pipe, and left
		// to default the owner can be the Administrators group when we run elevated.
		SecurityDescriptor: fmt.Sprintf("O:%[1]sD:P(A;;GA;;;%[1]s)", sid),
	})
}

func (p *Pageant) pipeProxy() {
	listener, err := listenPageantPipe()
	if err != nil {
		log.Printf("Cannot create the pageant pipe: %v", err)
		return
	}
	defer listener.Close()
	debug.Printf("Listening on pageant pipe %s", listener.Addr())

	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Println(err)
			return
		}
		go p.pipeListen(conn)
	}
}

func (p *Pageant) pipeListen(pageantConn net.Conn) {
	defer pageantConn.Close()
	reader := bufio.NewReader(pageantConn)

	for {
		request, err := readRequest(reader)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.Printf("Pipe: %v", err)
			}
			return
		}
		debug.Printf("Pipe: request %s", debug.Message(request))

		result, err := p.PageantRequestHandler(p, request)
		if err != nil {
			log.Printf("Pipe: Error in PageantRequestHandler: %+v\n", err)
			return
		}
		debug.Printf("Pipe: reply %s", debug.Message(result))

		_, err = pageantConn.Write(result)
		if err != nil {
			debug.Printf("Pipe: cannot send reply: %v", err)
			return
		}
	}
}
