// Command bundle runs only in the Docker builder stage.
package main

import (
	"context"
	"log"
	"os"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: bundle SOURCE_DIRECTORY DESTINATION")
	}
	if err := voip.Bundle(context.Background(), os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}
