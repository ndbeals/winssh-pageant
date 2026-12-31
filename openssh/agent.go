//go:build windows
// +build windows

package openssh

import (
	"errors"
	"log"
	"time"

	"github.com/Microsoft/go-winio"

	"github.com/ndbeals/winssh-pageant/internal/debug"
)

// QueryAgent provides a way to query the named windows openssh agent pipe
func QueryAgent(pipeName string, buf []byte) (result []byte, err error) {
	if len(buf) > AgentMaxMessageLength {
		log.Printf("message too long: %d bytes", len(buf))
		return genericFail, nil
	}

	// The Windows agent never answers a message without a type, so don't wait for it
	if len(buf) <= 4 {
		log.Printf("message too short: %d bytes", len(buf))
		return genericFail, nil
	}

	start := time.Now()
	conn, err := winio.DialPipe(pipeName, nil)
	if err != nil {
		log.Printf("cannot connect to pipe %s: %s\n", pipeName, err.Error())
		return genericFail, nil
	}
	defer conn.Close()
	// If the agent needs the user to do something, give them time to do so, but don't wait forever.
	conn.SetDeadline(time.Now().Add(time.Second * 2))

	_, err = conn.Write(buf)
	if err != nil {
		log.Printf("cannot write ssh client request to agent pipe %s: %s\n", pipeName, err.Error())
		return genericFail, nil
	}

	conn.SetDeadline(time.Now().Add(time.Second * 60)) // Update deadline
	debug.Printf("Agent: sent request %s to %s", debug.Message(buf), pipeName)
	result, err = readReply(conn)
	if err != nil {
		switch {
		case errors.Is(err, winio.ErrTimeout):
			log.Printf("Timeout waiting for user input %s: %s\n", pipeName, err.Error())
		default:
			log.Printf("Cannot read reply from pipe %s: %s\n", pipeName, err.Error())
		}
	}
	debug.Printf("Agent: reply %s after %s", debug.Message(result), time.Since(start).Round(time.Millisecond))

	// result is genericFail if reading failed, so the client still gets an answer
	return result, nil
}
