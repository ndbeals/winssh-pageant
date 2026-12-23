// Package debug holds the logging that only --verbose turns on.
package debug

import (
	"fmt"
	"log"
)

// Enabled turns Printf on. It is off by default so that importers of the other packages only see errors.
var Enabled bool

// Printf logs through the standard logger if Enabled.
func Printf(format string, v ...interface{}) {
	if Enabled {
		log.Printf(format, v...)
	}
}

// Message sums up an agent protocol message for the log: its type and length, never its contents.
func Message(message []byte) string {
	if len(message) < 5 {
		return fmt.Sprintf("%d bytes", len(message))
	}
	return fmt.Sprintf("type %d, %d bytes", message[4], len(message))
}
