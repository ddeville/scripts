// Exercise remote.Open from a workstation binary other than tmux-session.
package main

import (
	"context"
	"log"
	"os"

	"github.com/ddeville/scripts/tools/internal/session/remote"
)

func main() {
	fork := &remote.ForkOptions{Thread: os.Args[3]}
	if _, _, err := remote.Open(context.Background(), os.Args[1], os.Args[2], remote.Options{Fork: fork}); err != nil {
		log.Fatal(err)
	}
}
