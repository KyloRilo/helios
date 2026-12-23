package consul

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/hashicorp/consul/api"
)

func ClearAmbientConsulEnv() {
	for _, entry := range os.Environ() {
		if strings.HasPrefix(strings.ToUpper(entry), "CONSUL_") {
			key := strings.SplitN(entry, "=", 2)[0]
			_ = os.Unsetenv(key)
		}
	}
}

func APIClient(addr string) (*api.Client, error) {
	cfg := api.DefaultConfig()
	cfg.Address = strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://")
	cfg.Scheme = "http"
	cfg.Token = ""
	cfg.TokenFile = ""
	cfg.HttpAuth = nil
	cfg.Namespace = ""
	cfg.Partition = ""
	cfg.HttpClient = &http.Client{Timeout: 12 * time.Second}
	return api.NewClient(cfg)
}

func Controller(addr string) (*consul.ConsulController, error) {
	return consul.NewConsulControllerWithAddr(addr)
}

func Acquire(ctx context.Context, ctrl *consul.ConsulController, cluster, owner string) (*consul.BootstrapLockLease, error) {
	return ctrl.AcquireBootstrapLock(ctx, cluster, owner)
}

func FencedStore(ctrl *consul.ConsulController, cluster string, lease *consul.BootstrapLockLease) (*consul.ConsulStateStore, error) {
	return ctrl.StateStoreForBootstrapLease(cluster, lease)
}

func StoreForSession(ctrl *consul.ConsulController, cluster, session string) (*consul.ConsulStateStore, error) {
	return ctrl.StateStoreForBootstrapSession(cluster, session)
}

func WaitSessionGone(ctx context.Context, client *api.Client, id string) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			entry, _, err := client.Session().Info(id, &api.QueryOptions{RequireConsistent: true})
			if err != nil {
				return fmt.Errorf("query session %s: %w", id, err)
			}
			if entry == nil {
				return nil
			}
		}
	}
}

func LockSession(ctx context.Context, client *api.Client, cluster string) (string, error) {
	pair, _, err := client.KV().Get("helios/bootstrap/"+cluster+"/lock", nil)
	if err != nil {
		return "", err
	}
	if pair == nil {
		return "", nil
	}
	return pair.Session, nil
}

func KVModifyIndex(ctx context.Context, client *api.Client, key string) (uint64, []byte, error) {
	pair, _, err := client.KV().Get(key, nil)
	if err != nil {
		return 0, nil, err
	}
	if pair == nil {
		return 0, nil, nil
	}
	return pair.ModifyIndex, append([]byte(nil), pair.Value...), nil
}

// CleanupCluster removes only one test cluster's state and lock sessions.
func CleanupCluster(ctx context.Context, client *api.Client, cluster string) error {
	var errs []string
	sessions, _, err := client.Session().List(nil)
	if err != nil {
		errs = append(errs, err.Error())
	}
	wantName := "helios-bootstrap-" + cluster
	for _, session := range sessions {
		if session.Name != wantName {
			continue
		}
		if _, err := client.Session().Destroy(session.ID, nil); err != nil {
			errs = append(errs, err.Error())
		}
	}
	for _, prefix := range []string{
		"helios/clusters/" + cluster + "/",
		"helios/bootstrap/" + cluster + "/",
	} {
		if _, err := client.KV().DeleteTree(prefix, nil); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}
