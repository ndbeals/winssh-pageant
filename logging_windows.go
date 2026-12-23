package main

import (
	"log"

	"github.com/ndbeals/winssh-pageant/internal/debug"
	"github.com/ndbeals/winssh-pageant/internal/win"
)

// enableLogging attaches to the parent console unless the output is redirected. Closing that
// console then ends the process too, so this is only done when asked for.
func enableLogging() {
	debug.Enabled = true
	if err := win.FixConsoleIfNeeded(); err != nil {
		log.Printf("FixConsoleOutput: %v\n", err)
	}
}
