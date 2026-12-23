package openssh

import (
	"encoding/binary"
	"fmt"
	"io"
)

// AgentMaxMessageLength is the maximum length of a message sent to the agent
const (
	AgentMaxMessageLength      = 1<<14 - 1 // 16383
	SSH_AGENT_FAIL        byte = 0x05
)

// AgentMaxReplyLength is the largest length accepted in a reply from the agent, not counting the
// 4 byte prefix. It matches the limit OpenSSH enforces on both its agent and its clients.
// Replies may be larger than AgentMaxMessageLength.
const AgentMaxReplyLength = 256 * 1024

var genericFail = []byte{0x00, 0x00, 0x00, 0x01, SSH_AGENT_FAIL}

// readReply reads one length prefixed reply from the agent and returns it, prefix included.
// The result is always a well formed message: on error it is genericFail.
func readReply(r io.Reader) ([]byte, error) {
	// <https://github.com/openssh/openssh-portable/blob/4e636cf/PROTOCOL.agent>
	// first 4 bytes are messageSizeBuf uint32
	messageSizeBuf := make([]byte, 4)
	if _, err := io.ReadFull(r, messageSizeBuf); err != nil {
		return genericFail, fmt.Errorf("cannot read message size: %w", err)
	}
	messageSize := binary.BigEndian.Uint32(messageSizeBuf)
	// The size includes the type byte, so it cannot be 0
	if messageSize == 0 || messageSize > AgentMaxReplyLength {
		return genericFail, fmt.Errorf("invalid message size %d", messageSize)
	}

	// next byte is the reply type code
	replyCode := make([]byte, 1)
	if _, err := io.ReadFull(r, replyCode); err != nil {
		return genericFail, fmt.Errorf("cannot read message type: %w", err)
	}
	if replyCode[0] == SSH_AGENT_FAIL {
		return genericFail, nil
	}

	// https://datatracker.ietf.org/doc/html/draft-miller-ssh-agent-04#section-3
	// Empty when the type byte was the whole message, ReadFull then returns without reading
	messageContents := make([]byte, messageSize-1)
	if _, err := io.ReadFull(r, messageContents); err != nil {
		return genericFail, fmt.Errorf("cannot read message contents: %w", err)
	}

	concatResults := append(messageSizeBuf, replyCode...)
	concatResults = append(concatResults, messageContents...)

	return concatResults, nil
}
