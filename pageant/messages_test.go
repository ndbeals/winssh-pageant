package pageant

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/ndbeals/winssh-pageant/openssh"
)

// prefixed returns a message of the given length, not counting the 4 byte length prefix.
func prefixed(length int) []byte {
	message := make([]byte, 4+length)
	binary.BigEndian.PutUint32(message, uint32(length))
	for i := 4; i < len(message); i++ {
		message[i] = byte(i)
	}
	return message
}

func TestReadRequest(t *testing.T) {
	for _, length := range []int{0, 1, 500, openssh.AgentMaxReplyLength} {
		want := prefixed(length)
		// followed by the start of the next request, which has to be left alone
		r := bytes.NewReader(append(prefixed(length), 0xff))

		got, err := readRequest(r)
		if err != nil {
			t.Fatalf("readRequest() length %d: error = %v", length, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("readRequest() length %d: got %d bytes, want %d", length, len(got), len(want))
		}
		if r.Len() != 1 {
			t.Errorf("readRequest() length %d: left %d bytes, want 1", length, r.Len())
		}
	}
}

func TestReadRequestTooLong(t *testing.T) {
	for _, length := range []uint32{openssh.AgentMaxReplyLength + 1, 1<<32 - 1} {
		input := []byte{0, 0, 0, 0, 1, 2, 3}
		binary.BigEndian.PutUint32(input, length)
		r := bytes.NewReader(input)

		if _, err := readRequest(r); err == nil {
			t.Errorf("readRequest() length %d: error = nil, want an error", length)
		}
		// rejected on the length alone
		if r.Len() != 3 {
			t.Errorf("readRequest() length %d: left %d bytes, want 3", length, r.Len())
		}
	}
}

func TestReadRequestTruncated(t *testing.T) {
	tests := []struct {
		input []byte
		want  error
	}{
		{nil, io.EOF},
		{[]byte{0, 0}, io.ErrUnexpectedEOF},
		{[]byte{0, 0, 0, 5}, io.EOF},
		{[]byte{0, 0, 0, 5, 1}, io.ErrUnexpectedEOF},
	}
	for _, tt := range tests {
		if _, err := readRequest(bytes.NewReader(tt.input)); !errors.Is(err, tt.want) {
			t.Errorf("readRequest(%v) error = %v, want %v", tt.input, err, tt.want)
		}
	}
}

func TestViewRequest(t *testing.T) {
	tests := []struct {
		name   string
		view   int // size of the shared memory
		length uint32
		ok     bool
	}{
		{"small", 4096, 5, true},
		{"fills the view", 4096, 4092, true},
		{"longer than the view", 4096, 4093, false},
		{"at the request limit", 262144, openssh.AgentMaxMessageLength - 4, true},
		{"over the request limit", 262144, openssh.AgentMaxMessageLength - 3, false},
		{"would wrap around", 4096, 1<<32 - 1, false},
		{"view too small for a length", 3, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			view := make([]byte, tt.view)
			if tt.view >= 4 {
				binary.BigEndian.PutUint32(view, tt.length)
			}

			got, err := viewRequest(view)
			if (err == nil) != tt.ok {
				t.Fatalf("viewRequest() error = %v, want ok = %v", err, tt.ok)
			}
			if tt.ok && (len(got) != int(tt.length)+4 || cap(got) != len(got)) {
				t.Errorf("viewRequest() len %d cap %d, want both %d", len(got), cap(got), tt.length+4)
			}
		})
	}
}

func TestWriteViewReply(t *testing.T) {
	for _, length := range []int{1, 4092} {
		view := make([]byte, 4096)
		reply := prefixed(length)
		if !writeViewReply(view, reply) {
			t.Errorf("writeViewReply() length %d didn't fit", length)
		}
		if !bytes.Equal(view[:len(reply)], reply) {
			t.Errorf("writeViewReply() length %d: reply not copied", length)
		}
	}

	view := make([]byte, 4096)
	if writeViewReply(view, prefixed(4093)) {
		t.Error("writeViewReply() of a reply larger than the view fit")
	}
	want := make([]byte, 4096)
	copy(want, agentFailure)
	if !bytes.Equal(view, want) {
		t.Errorf("writeViewReply() left %x..., want only a failure message", view[:12])
	}
}
