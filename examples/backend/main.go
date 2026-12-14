// Command backend is a gRPC service for trying quay: test.v1.Echo, with
// google.api.http annotations, reflection and health.
//
//	go run ./examples/backend
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/luminyra/quay/internal/testbackend"
)

func main() {
	address := flag.String("addr", "127.0.0.1:50051", "address to listen on")
	flag.Parse()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	backend, err := testbackend.StartOn(*address, "demo")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer backend.Close()
	fmt.Println("test.v1.Echo listening on", backend.Address)
	<-stop
}
