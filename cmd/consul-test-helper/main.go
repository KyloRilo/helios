package main

import (
	"fmt"
	"os"

	"github.com/KyloRilo/helios/internal/testutil/consul"
)

func main() {
	addr := os.Getenv(consul.HelperAddrEnv)
	cluster := os.Getenv(consul.HelperClusterEnv)
	if err := consul.ValidateHelperEnv(addr, cluster); err != nil {
		fmt.Fprintf(os.Stderr, "invalid helper configuration: %v\n", err)
		os.Exit(2)
	}
	os.Exit(consul.RunHelperProcess())
}
