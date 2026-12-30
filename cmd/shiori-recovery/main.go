// Command shiori-recovery runs outside the replaceable desktop tree.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/3arc-dev/shiori/internal/update"
)

func main() {
	var err error
	args := os.Args[1:]
	switch {
	case len(args) == 2 && args[0] == "launch-recovery" && args[1] == "--json":
		err = update.Command(context.Background(), []string{"update", "recover", "--launch", "--json"}, os.Stdout, "")
	case len(args) == 4 && args[0] == "bootstrap":
		err = update.Bootstrap(args[1], args[2], args[3])
	case len(args) == 2 && args[0] == "apply":
		err = update.Apply(args[1])
	case (len(args) == 1 || len(args) == 2 && args[1] == "--json") && (args[0] == "recover" || args[0] == "status"):
		err = update.Command(context.Background(), append([]string{"update"}, args...), os.Stdout, "")
	default:
		fmt.Fprintln(os.Stderr, "usage: shiori-recovery bootstrap PUBLIC_PIN CATALOG ARCHIVE | status | recover")
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Shiori recovery operation failed. Check the signed files, installation and status.")
		os.Exit(1)
	}
}
