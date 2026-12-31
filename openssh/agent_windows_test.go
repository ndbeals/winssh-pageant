package openssh

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
)

// The Windows agent keeps waiting for the rest of an empty message, which took a minute to time out.
func TestQueryAgentEmptyMessage(t *testing.T) {
	const pipe = `\\.\pipe\winssh-pageant-test-agent`
	listener, err := winio.ListenPipe(pipe, nil)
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

	start := time.Now()
	reply, err := QueryAgent(pipe, []byte{0, 0, 0, 0})
	if err != nil || !bytes.Equal(reply, genericFail) {
		t.Errorf("QueryAgent() = %x, %v, want %x", reply, err, genericFail)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("QueryAgent() took %s", took)
	}
}
