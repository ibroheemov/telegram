// devws connects to the Jamgram WebSocket as a user and prints every event it receives.
// It stands in for a second phone during manual testing: while it runs, the user shows as online.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"

	"github.com/coder/websocket"
)

func main() {
	token := flag.String("token", "", "access token of the user to connect as")
	url := flag.String("url", "ws://localhost:8080/v1/ws", "WebSocket URL")
	flag.Parse()
	if *token == "" {
		log.Fatal("usage: devws -token <access token>")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	conn, _, err := websocket.Dial(ctx, *url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + *token}}})
	if err != nil {
		log.Fatal(err)
	}
	defer conn.CloseNow()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		fmt.Println(string(data))
	}
}
