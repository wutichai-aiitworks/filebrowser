package main

import (
	"os"

	"github.com/filebrowser/filebrowser/v2/cmd"
	"github.com/filebrowser/filebrowser/v2/scm"
)

func main() {
	// Started by git as GIT_ASKPASS for a source-control network operation:
	// answer the credential prompt and exit (see scm/askpass.go).
	if scm.IsAskpass() {
		os.Exit(scm.AskpassMain(os.Args, os.Stdout))
	}
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
