//go:build windows
// +build windows

package openssh

import (
	"errors"
	"fmt"
	"time"

	"github.com/Microsoft/go-winio"
)

// QueryAgent provides a way to query the named windows openssh agent pipe
func QueryAgent(pipeName string, buf []byte) (result []byte, err error) {
	if len(buf) > AgentMaxMessageLength {
		fmt.Println("message too long")
		return genericFail, nil
	}

	conn, err := winio.DialPipe(pipeName, nil)
	if err != nil {
		fmt.Printf("cannot connect to pipe %s: %s\n", pipeName, err.Error())
		return genericFail, nil
	}
	defer conn.Close()
	// If the agent needs the user to do something, give them time to do so, but don't wait forever.
	conn.SetDeadline(time.Now().Add(time.Second * 2))

	_, err = conn.Write(buf)
	if err != nil {
		fmt.Printf("cannot write ssh client request to agent pipe %s: %s\n", pipeName, err.Error())
		return genericFail, nil
	}

	conn.SetDeadline(time.Now().Add(time.Second * 60)) // Update deadline
	result, err = readReply(conn)
	if err != nil {
		switch {
		case errors.Is(err, winio.ErrTimeout):
			fmt.Printf("Timeout waiting for user input %s: %s\n", pipeName, err.Error())
		default:
			fmt.Printf("Cannot read reply from pipe %s: %s\n", pipeName, err.Error())
		}
	}

	// result is genericFail if reading failed, so the client still gets an answer
	return result, nil
}
