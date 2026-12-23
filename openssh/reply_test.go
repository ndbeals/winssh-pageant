package openssh

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

// fakePipe hands out at most one chunk per Read, as a byte mode named pipe may.
type fakePipe struct {
	chunks [][]byte
	err    error // returned once the chunks are used up, io.EOF if nil
}

func (p *fakePipe) Read(b []byte) (int, error) {
	// go-winio passes an empty read on to ReadFile, which waits for data until the deadline
	if len(b) == 0 {
		return 0, errors.New("empty read would block")
	}
	if len(p.chunks) == 0 {
		if p.err != nil {
			return 0, p.err
		}
		return 0, io.EOF
	}
	n := copy(b, p.chunks[0])
	p.chunks[0] = p.chunks[0][n:]
	if len(p.chunks[0]) == 0 {
		p.chunks = p.chunks[1:]
	}
	return n, nil
}

func (p *fakePipe) unread() []byte {
	return bytes.Join(p.chunks, nil)
}

// message builds a length prefixed message with the given type and contents.
func message(code byte, contents []byte) []byte {
	msg := make([]byte, 5, 5+len(contents))
	binary.BigEndian.PutUint32(msg, uint32(1+len(contents)))
	msg[4] = code
	return append(msg, contents...)
}

func TestReadReply(t *testing.T) {
	// SSH_AGENT_IDENTITIES_ANSWER with no keys
	normal := message(12, []byte{0, 0, 0, 0})
	// more than AgentMaxMessageLength, which only limits requests
	large := message(12, bytes.Repeat([]byte{0xab}, maxAgentReplyLength-1))

	tests := []struct {
		name   string
		chunks [][]byte
		want   []byte
	}{
		{"length 1 success", [][]byte{message(6, nil)}, message(6, nil)},
		{"normal reply", [][]byte{normal}, normal},
		{
			"split into chunks",
			[][]byte{normal[:2], normal[2:4], normal[4:5], normal[5:7], normal[7:]},
			normal,
		},
		{"largest allowed reply", [][]byte{large[:4096], large[4096:]}, large},
		{"agent failure", [][]byte{message(SSH_AGENT_FAIL, nil)}, genericFail},
		{"agent failure with contents", [][]byte{message(SSH_AGENT_FAIL, []byte{1, 2})}, genericFail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readReply(&fakePipe{chunks: tt.chunks})
			if err != nil {
				t.Fatalf("readReply() error = %v", err)
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("readReply() = %d bytes %.16x, want %d bytes %.16x", len(got), got, len(tt.want), tt.want)
			}
		})
	}
}

func TestReadReplyTruncated(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  error
	}{
		{"nothing", nil, io.EOF},
		{"in size", []byte{0, 0}, io.ErrUnexpectedEOF},
		{"before type", []byte{0, 0, 0, 5}, io.EOF},
		{"before contents", []byte{0, 0, 0, 5, 12}, io.EOF},
		{"in contents", []byte{0, 0, 0, 5, 12, 0, 0}, io.ErrUnexpectedEOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readReply(&fakePipe{chunks: [][]byte{tt.input}})
			if !errors.Is(err, tt.want) {
				t.Errorf("readReply() error = %v, want %v", err, tt.want)
			}
			if !bytes.Equal(got, genericFail) {
				t.Errorf("readReply() = %x, want %x", got, genericFail)
			}
		})
	}
}

func TestReadReplyInvalidSize(t *testing.T) {
	tests := []struct {
		name string
		size uint32
	}{
		{"zero", 0},
		{"one over the limit", maxAgentReplyLength + 1},
		{"largest uint32", 1<<32 - 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			size := make([]byte, 4)
			binary.BigEndian.PutUint32(size, tt.size)
			rest := []byte{12, 0, 0, 0, 0}
			pipe := &fakePipe{chunks: [][]byte{size, rest}}

			got, err := readReply(pipe)
			if err == nil {
				t.Error("readReply() error = nil, want an error")
			}
			if !bytes.Equal(got, genericFail) {
				t.Errorf("readReply() = %x, want %x", got, genericFail)
			}
			// rejected on the size alone, before anything is allocated or read for it
			if !bytes.Equal(pipe.unread(), rest) {
				t.Errorf("unread = %x, want %x", pipe.unread(), rest)
			}
		})
	}
}

// QueryAgent relies on errors.Is to recognise winio.ErrTimeout.
func TestReadReplyWrapsReadError(t *testing.T) {
	timeout := errors.New("i/o timeout")
	full := message(12, []byte{0, 0, 0, 0})

	// fail while reading each of the size, type and contents
	for _, n := range []int{0, 4, 5} {
		_, err := readReply(&fakePipe{chunks: [][]byte{full[:n]}, err: timeout})
		if !errors.Is(err, timeout) {
			t.Errorf("after %d bytes: readReply() error = %v, want it to wrap %v", n, err, timeout)
		}
	}
}
