package main

import (
	"fmt"
	"io"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

type cds struct {
	dwData uintptr
	cbData uint32
	lpData uintptr
}

var (
	user32      = windows.NewLazySystemDLL("user32.dll")
	sendMsg     = user32.NewProc("SendMessageW")
	sendMsgTO   = user32.NewProc("SendMessageTimeoutW")
	handleCount = kernel32.NewProc("GetProcessHandleCount")
	createMapA  = kernel32.NewProc("CreateFileMappingA")
)

func pageantProc(t *testing.T) windows.Handle {
	var pid uint32
	windows.GetWindowThreadProcessId(windows.HWND(pageantWindow()), &pid)
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func alive(h windows.Handle) bool {
	e, _ := windows.WaitForSingleObject(h, 1500)
	return e == uint32(windows.WAIT_TIMEOUT)
}

func handles(h windows.Handle) (n uint32) {
	handleCount.Call(uintptr(h), uintptr(unsafe.Pointer(&n)))
	return
}

func request(t *testing.T, name string, flags uintptr, cb uint32, lp uintptr, body []byte) (uintptr, []byte) {
	n, _ := windows.BytePtrFromString(name)
	m, _, err := createMapA.Call(uintptr(windows.InvalidHandle), 0, windows.PAGE_READWRITE|flags, 0, 262144, uintptr(unsafe.Pointer(n)))
	if m == 0 {
		t.Fatal(err)
	}
	defer windows.CloseHandle(windows.Handle(m))
	var view []byte
	if flags == 0 {
		a, err := windows.MapViewOfFile(windows.Handle(m), windows.FILE_MAP_WRITE, 0, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.UnmapViewOfFile(a)
		view = unsafe.Slice((*byte)(unsafe.Pointer(a)), 262144)
		copy(view, body)
	}
	d := &cds{0x804e50ba, cb, lp}
	if lp == 0 {
		d.cbData, d.lpData = uint32(len(name)+1), uintptr(unsafe.Pointer(n))
	}
	r, _, _ := sendMsg.Call(uintptr(pageantWindow()), 74, 0, uintptr(unsafe.Pointer(d)))
	runtime.KeepAlive(n)
	return r, append([]byte(nil), view[:min(len(view), 16)]...)
}

func TestProbeNesting(t *testing.T) {
	const agent = `\\.\pipe\probe-agent`
	l, err := winio.ListenPipe(agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b := make([]byte, 5)
				if _, err := io.ReadFull(c, b); err != nil {
					return
				}
				time.Sleep(3 * time.Second)
				c.Write([]byte{0, 0, 0, 5, 12, 0, 0, 0, 0})
			}()
		}
	}()
	exe := buildPageant(t)
	for _, n := range []int{4, 10, 20, 40, 80} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			log := startPageant(t, exe, "--sshpipe", agent)
			h := pageantProc(t)
			var wg sync.WaitGroup
			var mu sync.Mutex
			ok := 0
			s := time.Now()
			for i := 0; i < n; i++ {
				i := i
				wg.Add(1)
				go func() {
					defer wg.Done()
					runtime.LockOSThread()
					r, b := request(t, fmt.Sprintf("Probe%d", i), 0, 0, 0, []byte{0, 0, 0, 1, 11})
					mu.Lock()
					defer mu.Unlock()
					if r == 1 && b[4] == 12 {
						ok++
					}
				}()
			}
			wg.Wait()
			took := time.Since(s)
			a := alive(h)
			l := log()
			t.Logf("PROBE nesting %d: ok %d in %v alive %v, log tail %q", n, ok, took, a, l[len(l)-min(len(l), 300):])
		})
	}
}
