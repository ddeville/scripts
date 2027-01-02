// Probe the wrapper from inside the persistent remote shell.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/ddeville/scripts/tools/internal/session/bridge"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := bridge.Dial(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	if _, err := client.Ping(ctx, &bridge.PingRequest{}); err != nil {
		log.Fatal(err)
	}

	fmt.Println(os.Getenv(bridge.SocketEnv))
}
