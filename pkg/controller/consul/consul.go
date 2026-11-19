package consul

import (
	"fmt"
	"os"

	"github.com/hashicorp/consul/api"
)

type ConsulController struct {
	client *api.Client
	addr   string
	config *api.Config
}

func NewConsulController() (*ConsulController, error) {
	cfg := api.DefaultConfig()
	addr := os.Getenv("CONSUL_HTTP_ADDR")
	if addr != "" {
		cfg.Address = addr
	}

	client, err := api.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("creating consul client: %w", err)
	}

	return &ConsulController{
		client: client,
		addr:   addr,
		config: cfg,
	}, nil
}

func NewConsulControllerWithAddr(addr string) (*ConsulController, error) {
	cfg := api.DefaultConfig()
	cfg.Address = addr

	client, err := api.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("creating consul client: %w", err)
	}

	return &ConsulController{
		client: client,
		addr:   addr,
		config: cfg,
	}, nil
}

func (c *ConsulController) SetToken(token string) {
	c.config.Token = token
	c.client, _ = api.NewClient(c.config)
}

func (c *ConsulController) IsAvailable() bool {
	_, err := c.client.Status().Leader()
	return err == nil
}

func (c *ConsulController) StateStore() *ConsulStateStore {
	return newConsulStateStore(c.client)
}

func (c *ConsulController) CatalogServices() (map[string][]string, error) {
	services, _, err := c.client.Catalog().Services(nil)
	if err != nil {
		return nil, fmt.Errorf("querying consul catalog: %w", err)
	}
	return services, nil
}

func (c *ConsulController) EnsureIntention(src, dst, action string) error {
	ixn := &api.Intention{
		SourceName:      src,
		DestinationName: dst,
		Action:          api.IntentionAction(action),
	}
	_, err := c.client.Connect().IntentionUpsert(ixn, nil)
	if err != nil {
		return fmt.Errorf("upserting intention %s->%s: %w", src, dst, err)
	}
	return nil
}

func (c *ConsulController) ClusterProviderConfig() *api.Config {
	return c.config
}

func bootstrapLockKey(cluster string) string {
	return fmt.Sprintf("helios/bootstrap/%s/lock", cluster)
}

func (c *ConsulController) SetBootstrapLock(cluster string) error {
	_, err := c.client.KV().Put(&api.KVPair{
		Key:   bootstrapLockKey(cluster),
		Value: []byte("locked"),
	}, nil)
	if err != nil {
		return fmt.Errorf("setting bootstrap lock: %w", err)
	}
	return nil
}

func (c *ConsulController) ReleaseBootstrapLock(cluster string) error {
	_, err := c.client.KV().Delete(bootstrapLockKey(cluster), nil)
	if err != nil {
		return fmt.Errorf("releasing bootstrap lock: %w", err)
	}
	return nil
}

func (c *ConsulController) IsBootstrapLocked(cluster string) (bool, error) {
	pair, _, err := c.client.KV().Get(bootstrapLockKey(cluster), nil)
	if err != nil {
		return false, fmt.Errorf("checking bootstrap lock: %w", err)
	}
	return pair != nil, nil
}

// CASKey performs a compare-and-swap write that only succeeds if the key
// does not already exist (ModifyIndex == 0). Returns true if this caller won.
func (c *ConsulController) CASKey(key, value string) (bool, error) {
	success, _, err := c.client.KV().CAS(&api.KVPair{
		Key:         key,
		Value:       []byte(value),
		ModifyIndex: 0,
	}, nil)
	if err != nil {
		return false, fmt.Errorf("consul CAS %q: %w", key, err)
	}
	return success, nil
}
