// Exercise the private SSH connection handoff used by worktree create.
package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"os"

	"github.com/ddeville/scripts/tools/internal/session/remote"
	"github.com/ddeville/scripts/tools/internal/sshmux"
)

func main() {
	ctx := context.Background()

	master, err := sshmux.ForSession(os.Args[1], rand.Text())
	if err != nil {
		log.Fatal(err)
	}

	if err := master.Connect(ctx, os.Getenv("SSH_AUTH_SOCK")); err != nil {
		log.Fatal(err)
	}

	fork := &remote.ForkOptions{Thread: os.Args[3]}
	if _, _, err := remote.OpenWithMaster(ctx, master, os.Args[2], remote.Options{Fork: fork}); err != nil {
		log.Fatal(err)
	}

	fmt.Println(master.Socket)
}
