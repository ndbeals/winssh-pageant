//go:build !windows
// +build !windows

package main

import "github.com/ndbeals/winssh-pageant/internal/debug"

func enableLogging() {
	debug.Enabled = true
}
