package model

import "testing"

func helios305RevisionCluster() HCluster {
	return helios305NamedCluster()
}

func helios305SetEnvRef(cluster *HCluster, ref SecretRef) {
	cluster.Services[0].SecretEnvRefs["DB_PASSWORD"] = ref
	cluster.Services[0].Environment["DB_PASSWORD"] = ref.ReferenceName()
	aggregate := cluster.SecretRefs["api"]
	aggregate.Environment = map[string]SecretRef{"DB_PASSWORD": ref}
	cluster.SecretRefs["api"] = aggregate
}

func helios305SetBuildRef(cluster *HCluster, ref SecretRef) {
	cluster.Services[0].Build.SecretBuildArgRefs["BUILD_TOKEN"] = ref
	cluster.Services[0].Build.Args["BUILD_TOKEN"] = ref.ReferenceName()
	aggregate := cluster.SecretRefs["api"]
	aggregate.BuildArgs = map[string]SecretRef{"BUILD_TOKEN": ref}
	cluster.SecretRefs["api"] = aggregate
}

func TestConfigRevision_BindsStructuredRefComponents(t *testing.T) {
	base := helios305RevisionCluster()
	baseline := ConfigRevision(base)
	cases := []struct {
		name   string
		mutate func(*HCluster)
	}{
		{"env namespace", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "other", Name: "db", Field: "password"})
		}},
		{"env name", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "other", Field: "password"})
		}},
		{"env field", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "db", Field: "token"})
		}},
		{"env instance", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "alpha", Field: "password"})
		}},
		{"env index mode", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "password", InstanceIsIndex: true})
		}},
		{"build namespace", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "other", Name: "db", Field: "token"})
		}},
		{"build name", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "other", Field: "token"})
		}},
		{"build field", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "db", Field: "password"})
		}},
		{"build instance", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "alpha", Field: "token"})
		}},
		{"build index mode", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "token", InstanceIsIndex: true})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cluster := helios305RevisionCluster()
			tc.mutate(&cluster)
			if ConfigRevision(cluster) == baseline {
				t.Fatal("config revision did not bind structured reference component")
			}
		})
	}
}

func TestResourceRevisionForDesired_BindsStructuredRefComponents(t *testing.T) {
	base := NewDesiredState(helios305RevisionCluster()).Resources[0]
	baseline := ResourceRevisionForDesired(base)
	cases := []struct {
		name   string
		mutate func(*DesiredResource)
	}{
		{"env namespace with identical rendering", func(r *DesiredResource) {
			r.Service.SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "other", Name: "db", Field: "password"}
		}},
		{"env instance with identical rendering", func(r *DesiredResource) {
			r.Service.SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "password"}
			r.Service.Environment["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "password"}.ReferenceName()
		}},
		{"build namespace with identical rendering", func(r *DesiredResource) {
			r.Service.Build.SecretArgRefs["BUILD_TOKEN"] = SecretRef{Namespace: "other", Name: "db", Field: "token"}
		}},
		{"env index mode with identical rendering", func(r *DesiredResource) {
			r.Service.SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "default", Field: "password", InstanceIsIndex: true}
			r.Service.Environment["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "default", Field: "password", InstanceIsIndex: true}.ReferenceName()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource := base.Clone()
			tc.mutate(&resource)
			if ResourceRevisionForDesired(resource) == baseline {
				t.Fatal("resource revision did not bind structured reference component")
			}
		})
	}
}

func TestSecretRevision_ValueOnlyChangesStableAndSentinelFree(t *testing.T) {
	parse := func(t *testing.T, sentinel string) *HCluster {
		t.Helper()
		cluster, err := ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + sentinel + `"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  service "api" {
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args = {
        BUILD_TOKEN = secret.db.value
      }
    }
    environment = {
      DB_PASSWORD = secret.db.value
    }
  }
}
`)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		return cluster
	}

	first := parse(t, "HELIOS305-ENV-7f3a91")
	second := parse(t, "HELIOS305-BUILD-9c4e28")
	firstDesired := NewDesiredState(*first)
	secondDesired := NewDesiredState(*second)

	if ConfigRevision(*first) != ConfigRevision(*second) {
		t.Fatal("value-only change altered config revision")
	}
	if firstDesired.Revision != secondDesired.Revision {
		t.Fatal("value-only change altered desired revision")
	}
	if ResourceRevisionForDesired(firstDesired.Resources[0]) != ResourceRevisionForDesired(secondDesired.Resources[0]) {
		t.Fatal("value-only change altered resource revision")
	}
	for _, revision := range []string{
		ConfigRevision(*first),
		firstDesired.Revision,
		ResourceRevisionForDesired(firstDesired.Resources[0]),
	} {
		assertNoModelSentinel(t, revision, "HELIOS305-ENV-7f3a91", "HELIOS305-BUILD-9c4e28")
	}
}

func TestSecretRevision_DeterministicAcrossOrdering(t *testing.T) {
	build := func(reverse bool) HCluster {
		cluster := helios305RevisionCluster()
		worker := HService{
			Name:  "worker",
			Image: "example/worker:1",
			Environment: map[string]string{
				"TOKEN":    "secret.db.token",
				"PASSWORD": "secret.db.password",
			},
			SecretEnvRefs: map[string]SecretRef{
				"TOKEN":    {Namespace: "apps", Name: "db", Field: "token"},
				"PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
			},
		}
		cluster.Services = append(cluster.Services, worker)
		workerRefs := ServiceSecretRefs{Environment: worker.SecretEnvRefs}
		cluster.SecretRefs["worker"] = workerRefs
		if reverse {
			cluster.Services[0], cluster.Services[1] = cluster.Services[1], cluster.Services[0]
			cluster.Secrets[0].Fields[0], cluster.Secrets[0].Fields[1] = cluster.Secrets[0].Fields[1], cluster.Secrets[0].Fields[0]
			cluster.Secrets[0].References[0], cluster.Secrets[0].References[1] = cluster.Secrets[0].References[1], cluster.Secrets[0].References[0]
		}
		return cluster
	}

	first := build(false)
	second := build(true)
	if ConfigRevision(first) != ConfigRevision(second) {
		t.Fatal("map/service/declaration ordering changed config revision")
	}
	firstDesired := NewDesiredState(first)
	secondDesired := NewDesiredState(second)
	firstByKey := firstDesired.ResourceMap()
	secondByKey := secondDesired.ResourceMap()
	for key := range firstByKey {
		if ResourceRevisionForDesired(*firstByKey[key]) != ResourceRevisionForDesired(*secondByKey[key]) {
			t.Fatalf("ordering changed resource revision for %s", key)
		}
	}
}