package pageant

import (
	"encoding/binary"
	"fmt"
	"io"

	"github.com/ndbeals/winssh-pageant/openssh"
)

var agentFailure = []byte{0x00, 0x00, 0x00, 0x01, openssh.SSH_AGENT_FAIL}

// readRequest reads one length prefixed request from a pipe client and returns it, prefix included.
// The client picks the length, so it is checked before anything is allocated for it.
func readRequest(r io.Reader) ([]byte, error) {
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(r, lenBuf); err != nil {
		return nil, err
	}

	length := binary.BigEndian.Uint32(lenBuf)
	if length > openssh.AgentMaxReplyLength {
		return nil, fmt.Errorf("request length %d is over the limit of %d", length, openssh.AgentMaxReplyLength)
	}

	request := make([]byte, 4+int(length))
	copy(request, lenBuf)
	if _, err := io.ReadFull(r, request[4:]); err != nil {
		return nil, fmt.Errorf("cannot read request: %w", err)
	}
	return request, nil
}

// viewRequest returns the request at the start of the shared memory of a WM_COPYDATA client.
func viewRequest(view []byte) ([]byte, error) {
	if len(view) < 4 {
		return nil, fmt.Errorf("shared memory of %d bytes is too small", len(view))
	}

	length := binary.BigEndian.Uint32(view)
	if length > openssh.AgentMaxMessageLength-4 || int(length) > len(view)-4 {
		return nil, fmt.Errorf("request length %d is too long, shared memory is %d bytes", length, len(view))
	}

	end := 4 + int(length)
	return view[:end:end], nil
}

// writeViewReply puts reply in the shared memory of a WM_COPYDATA client. A truncated reply is
// garbage to the client, so one which doesn't fit is replaced with a failure message.
func writeViewReply(view, reply []byte) (fits bool) {
	if len(reply) > len(view) {
		copy(view, agentFailure)
		return false
	}
	copy(view, reply)
	return true
}
