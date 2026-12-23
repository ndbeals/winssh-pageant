package main

import (
	"flag"
	"io"
	"log"

	"github.com/ndbeals/winssh-pageant/pageant"
)

var (
	sshPipe       = flag.String("sshpipe", `\\.\pipe\openssh-ssh-agent`, "Named pipe for Windows OpenSSH agent")
	noPageantPipe = flag.Bool("no-pageant-pipe", false, "Toggle pageant named pipe proxying (this is different from the windows OpenSSH pipe)")
	verbose       = flag.Bool("verbose", false, "Log to the console winssh-pageant was started from")
)

func main() {
	flag.Parse()

	if *verbose {
		enableLogging()
	} else {
		log.SetOutput(io.Discard)
	}

	p := pageant.NewDefaultHandler(*sshPipe, !*noPageantPipe)

	p.Run()
}
