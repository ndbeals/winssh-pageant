package main

import (
	"encoding/binary"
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

	"github.com/ndbeals/winssh-pageant/openssh"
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

func TestProbeEndSession(t *testing.T) {
	log := startPageant(t, buildPageant(t))
	h := pageantProc(t)
	r, _, _ := sendMsg.Call(uintptr(pageantWindow()), 17, 0, 0)
	t.Logf("PROBE WM_QUERYENDSESSION returned %d, alive after: %v", r, alive(h))
	_ = log
}

func TestProbeMalformed(t *testing.T) {
	exe := buildPageant(t)
	for _, tt := range []struct {
		name  string
		flags uintptr
		cb    uint32
		lp    uintptr
	}{{"badptr", 0, 0, 0x1234}, {"reserve", 0x04000000, 0, 0}} {
		t.Run(tt.name, func(t *testing.T) {
			log := startPageant(t, exe)
			h := pageantProc(t)
			r, _ := request(t, "Probe"+tt.name, tt.flags, tt.cb, tt.lp, []byte{0, 0, 0, 1, 11})
			a := alive(h)
			l := log()
			t.Logf("PROBE %s returned %d alive %v log %.1500s", tt.name, r, a, l)
		})
	}
}

func TestProbeAgent(t *testing.T) {
	for ty := 0; ty < 32; ty++ {
		for _, n := range []int{0, 4, 40} {
			if ty == 19 || ty == 9 || ty == 18 {
				continue
			}
			b := make([]byte, 5+n)
			binary.BigEndian.PutUint32(b, uint32(1+n))
			b[4] = byte(ty)
			s := time.Now()
			r, err := openssh.QueryAgent(`\\.\pipe\openssh-ssh-agent`, b)
			if d := time.Since(s); d > 500*time.Millisecond || ty < 2 || ty == 11 {
				t.Logf("PROBE type %d body %d: %v %x %v", ty, n, d, r[:min(len(r), 8)], err)
			}
		}
	}
	s := time.Now()
	r, err := openssh.QueryAgent(`\\.\pipe\openssh-ssh-agent`, []byte{0, 0, 0, 0})
	t.Logf("PROBE empty: %v %x %v", time.Since(s), r, err)
}

func TestProbeStress(t *testing.T) {
	log := startPageant(t, buildPageant(t))
	h := pageantProc(t)
	l := log()
	i := strings.Index(l, "pageant pipe ")
	pipe := strings.TrimSpace(strings.SplitN(l[i+13:], "\n", 2)[0])
	list := []byte{0, 0, 0, 1, 11}
	for i := 0; i < 20; i++ {
		request(t, "ProbeWarm", 0, 0, 0, list)
	}
	t.Logf("PROBE handles at start %d", handles(h))
	to := 10 * time.Second
	for round := 0; round < 3; round++ {
		var wg sync.WaitGroup
		for w := 0; w < 16; w++ {
			w := w
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 100; i++ {
					switch w % 4 {
					case 0: // connect and close at once
						if c, err := winio.DialPipe(pipe, &to); err == nil {
							c.Close()
						} else {
							t.Logf("PROBE dial: %v", err)
							return
						}
					case 1: // leave without the reply
						if c, err := winio.DialPipe(pipe, &to); err == nil {
							c.Write(list)
							c.Close()
						}
					case 2:
						c, err := winio.DialPipe(pipe, &to)
						if err != nil {
							t.Logf("PROBE dial: %v", err)
							return
						}
						c.SetDeadline(time.Now().Add(20 * time.Second))
						c.Write(list)
						b := make([]byte, 5)
						if _, err := io.ReadFull(c, b); err != nil || b[4] != 12 {
							t.Logf("PROBE reply %x %v", b, err)
						}
						c.Close()
					case 3:
						if r, b := request(t, fmt.Sprintf("Probe%d", w), 0, 0, 0, list); r != 1 || b[4] != 12 {
							t.Logf("PROBE copydata %d %x", r, b)
						}
					}
				}
			}()
		}
		wg.Wait()
		t.Logf("PROBE round %d handles %d alive %v", round, handles(h), alive(h))
	}
	for _, s := range strings.Split(log(), "\n") {
		if !strings.Contains(s, "request type") && !strings.Contains(s, "reply type") && !strings.Contains(s, "EOF") {
			t.Logf("LOG %.300s", s)
		}
	}
}
