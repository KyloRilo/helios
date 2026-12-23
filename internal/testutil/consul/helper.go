package consul

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"

	controller "github.com/KyloRilo/helios/pkg/controller/consul"
)

const (
	HelperGate       = "HELIOS_CONSUL_HELPER"
	HelperAddrEnv    = "HELIOS_CONSUL_HELPER_ADDR"
	HelperClusterEnv = "HELIOS_CONSUL_HELPER_CLUSTER"
)

type HelperProcess struct {
	Cluster string `json:"cluster"`
	Session string `json:"session"`
	PID     int    `json:"pid"`
}

func RunHelperProcess() int {
	ctrl, err := controller.NewConsulControllerWithAddr(os.Getenv(HelperAddrEnv))
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper controller: %v\n", err)
		return 2
	}
	lease, err := ctrl.AcquireBootstrapLock(context.Background(), os.Getenv(HelperClusterEnv), "crash-helper")
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper acquire: %v\n", err)
		return 3
	}
	out, _ := json.Marshal(HelperProcess{
		Cluster: os.Getenv(HelperClusterEnv),
		Session: lease.SessionID(),
		PID:     os.Getpid(),
	})
	fmt.Println(string(out))
	_ = os.Stdout.Sync()
	select {}
}

func StartHelperProcess(addr, cluster string, timeout time.Duration) (*exec.Cmd, HelperProcess, error) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(),
		HelperGate+"=1",
		HelperAddrEnv+"="+addr,
		HelperClusterEnv+"="+cluster,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, HelperProcess{}, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, HelperProcess{}, err
	}

	result := make(chan HelperProcess, 1)
	go func() {
		var out HelperProcess
		_ = json.NewDecoder(stdout).Decode(&out)
		result <- out
	}()

	select {
	case out := <-result:
		if out.Session == "" {
			_ = cmd.Process.Kill()
			return nil, HelperProcess{}, fmt.Errorf("helper did not report a session")
		}
		return cmd, out, nil
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		return nil, HelperProcess{}, fmt.Errorf("helper did not acquire within %s", timeout)
	}
}
