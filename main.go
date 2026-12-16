package main

import (
	"os"

	"nixmug/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
