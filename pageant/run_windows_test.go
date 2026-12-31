package pageant

import (
	"bytes"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/ndbeals/winssh-pageant/internal/security"
	"github.com/ndbeals/winssh-pageant/internal/win"
)

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	procSendMessage        = user32.NewProc("SendMessageW")
	procSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
)

func mapMemory(t *testing.T, size uint32, name *uint16) uintptr {
	t.Helper()
	mapping, err := windows.CreateFileMapping(windows.InvalidHandle, nil, windows.PAGE_READWRITE, 0, size, name)
	if err != nil {
		t.Fatalf("CreateFileMapping: %v", err)
	}
	t.Cleanup(func() { windows.CloseHandle(mapping) })

	addr, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_WRITE, 0, 0, 0)
	if err != nil {
		t.Fatalf("MapViewOfFile: %v", err)
	}
	t.Cleanup(func() { windows.UnmapViewOfFile(addr) })
	return addr
}

func TestViewSize(t *testing.T) {
	// PuTTY's mappings are 8 KiB up to 0.70 and 256 KiB since
	for _, size := range []uint32{4096, 8192, 10000, 262144} {
		got, err := viewSize(mapMemory(t, size, nil))
		if err != nil {
			t.Fatalf("viewSize: %v", err)
		}
		// views are made of whole pages
		if want := int(size+4095) / 4096 * 4096; got != want {
			t.Errorf("viewSize() of a %d byte mapping = %d, want %d", size, got, want)
		}
	}
}

// Accessing memory which is only reserved crashes the process.
func TestViewSizeReserved(t *testing.T) {
	const secReserve = 0x4000000
	mapping, err := windows.CreateFileMapping(windows.InvalidHandle, nil, windows.PAGE_READWRITE|secReserve, 0, 8192, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(mapping)
	addr, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_WRITE, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.UnmapViewOfFile(addr)

	if size, err := viewSize(addr); err == nil {
		t.Errorf("viewSize() of reserved memory = %d, want an error", size)
	}
}

func TestPipeUsername(t *testing.T) {
	name, err := pipeUsername()
	if err != nil {
		t.Fatal(err)
	}
	if name == "" || strings.ContainsAny(name, `\@`) {
		t.Errorf("pipeUsername() = %q, want a bare user name", name)
	}
}

// PuTTY refuses to use a pipe which isn't owned by the user it runs as. That isn't the default
// for an elevated process, which is what CI runs as.
func TestPageantPipeSecurity(t *testing.T) {
	listener, err := listenPageantPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		io.Copy(io.Discard, conn)
	}()

	conn, err := winio.DialPipe(listener.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	handle := windows.Handle(conn.(interface{ Fd() uintptr }).Fd())
	got, err := windows.GetSecurityInfo(handle, windows.SE_KERNEL_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}

	user, err := security.GetUserSID()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := security.GetDefaultSID()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("user %s, default owner %s, pipe %s", user, owner, got)

	want, err := windows.SecurityDescriptorFromString(fmt.Sprintf("O:%[1]sD:P(A;;FA;;;%[1]s)", user))
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != want.String() {
		t.Errorf("pipe security = %s, want %s", got, want)
	}
}

// Send WM_COPYDATA requests the way PuTTY does, with different amounts of shared memory.
func TestCopyData(t *testing.T) {
	if doesPageantWindowExist() {
		t.Skip("Pageant is running")
	}

	// longer than an 8 KiB mapping, and than the limit on requests
	reply := prefixed(20000)
	requests := make(chan []byte, 1)
	slow := []byte{0, 0, 0, 1, 13}
	concurrent := []byte{0, 0, 0, 1, 14}
	release := make(chan struct{})
	p := New("", false, func(_ *Pageant, request []byte) ([]byte, error) {
		if bytes.Equal(request, concurrent) {
			time.Sleep(300 * time.Millisecond)
			return reply, nil
		}
		requests <- append([]byte(nil), request...)
		if bytes.Equal(request, slow) {
			<-release
		}
		return reply, nil
	})
	go p.Run()

	var window win.HWND
	for start := time.Now(); window == 0; window = win.FindWindow(wndClassNamePtr, nil) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("no Pageant window")
		}
		time.Sleep(10 * time.Millisecond)
	}

	send := func(t *testing.T, size uint32, request []byte) (ret uintptr, view []byte) {
		name := fmt.Sprintf("PageantRequestTest%d", size)
		wideName, err := windows.UTF16PtrFromString(name)
		if err != nil {
			t.Fatal(err)
		}
		addr := mapMemory(t, size, wideName)
		view = unsafe.Slice((*byte)(unsafe.Pointer(addr)), size)
		copy(view, request)

		ansiName, err := windows.BytePtrFromString(name)
		if err != nil {
			t.Fatal(err)
		}
		data := copyDataStruct{
			dwData: agentCopyDataID,
			cbData: uint32(len(name) + 1),
			lpData: uintptr(unsafe.Pointer(ansiName)),
		}
		ret, _, _ = procSendMessage.Call(uintptr(window), win.WM_COPYDATA, 0, uintptr(unsafe.Pointer(&data)))
		runtime.KeepAlive(ansiName)
		return ret, view
	}

	request := []byte{0, 0, 0, 1, 11}
	tests := []struct {
		size uint32
		want []byte
	}{
		{4096, agentFailure},
		{8192, agentFailure},
		{65536, reply},
		{262144, reply},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.size), func(t *testing.T) {
			ret, view := send(t, tt.size, request)
			if ret != 1 {
				t.Fatalf("SendMessage = %d, want 1", ret)
			}

			if got := <-requests; !bytes.Equal(got, request) {
				t.Errorf("handler got %x, want %x", got, request)
			}
			if !bytes.Equal(view[:len(tt.want)], tt.want) {
				t.Errorf("shared memory starts %x, want %x", view[:8], tt.want[:5])
			}
		})
	}

	// While the agent asks the user something, other programs still have to get answers from the window
	t.Run("during a slow request", func(t *testing.T) {
		type result struct {
			ret  uintptr
			view []byte
		}
		slowResult := make(chan result, 1)
		go func() {
			ret, view := send(t, 65536, slow)
			slowResult <- result{ret, view}
		}()
		if got := <-requests; !bytes.Equal(got, slow) {
			t.Fatalf("handler got %x, want %x", got, slow)
		}

		const abortIfHung = 2
		answered, _, err := procSendMessageTimeout.Call(uintptr(window), 0, 0, 0, abortIfHung, 5000, 0)
		if answered == 0 {
			t.Errorf("the window doesn't answer: %v", err)
		} else if ret, view := send(t, 262144, request); ret != 1 || !bytes.Equal(view[:len(reply)], reply) {
			t.Errorf("second request: SendMessage = %d, shared memory starts %x", ret, view[:8])
		} else {
			<-requests
		}

		select {
		case <-slowResult:
			t.Error("the slow request returned before its handler")
		default:
		}
		close(release)
		if got := <-slowResult; got.ret != 1 || !bytes.Equal(got.view[:len(reply)], reply) {
			t.Errorf("slow request: SendMessage = %d, shared memory starts %x", got.ret, got.view[:8])
		}
	})

	// More than Windows allows to be nested
	t.Run("many requests at once", func(t *testing.T) {
		var clients sync.WaitGroup
		for i := uint32(0); i < 40; i++ {
			size := 65536 + i*4096
			clients.Add(1)
			go func() {
				defer clients.Done()
				if ret, view := send(t, size, concurrent); ret != 1 || !bytes.Equal(view[:len(reply)], reply) {
					t.Errorf("SendMessage = %d, shared memory starts %x", ret, view[:8])
				}
			}()
		}
		clients.Wait()
	})
}
