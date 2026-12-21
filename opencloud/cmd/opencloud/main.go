package main

import (
	"fmt"
	"os"
	// the time zone data, so that TZ works in container images without time zone files,
	// e.g. for the revision cleanup, which counts days in the local time zone; a
	// dependency (OPA) imports it as well, but that's nothing to rely on
	_ "time/tzdata"

	"github.com/opencloud-eu/opencloud/opencloud/pkg/command"
)

func main() {
	if err := command.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
