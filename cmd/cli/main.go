package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	actorCtrl "github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/eval"
	"github.com/KyloRilo/helios/pkg/model/graph"
	"github.com/KyloRilo/helios/pkg/provider"
	awsprov "github.com/KyloRilo/helios/pkg/provider/aws"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/KyloRilo/helios/pkg/service/core"
	"github.com/asynkron/protoactor-go/cluster"
	"github.com/zclconf/go-cty/cty"
)

var cliSecretRedactor = secret.NewRedactor()

func sanitizeCLIError(err error) error {
	return secret.NewSafeError(err, cliSecretRedactor)
}

func cliRedact(text string) string {
	if cliSecretRedactor == nil {
		return text
	}
	return cliSecretRedactor.Redact(text)
}

// truncateRedacted redacts before truncating and never cuts a redaction
// marker into an invalid fragment. The full marker is kept when the value
// containing it has to be shortened.
func truncateRedacted(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	redacted := cliRedact(text)
	if len(redacted) <= limit {
		return redacted
	}
	if markerAt := strings.Index(redacted, secret.Marker); markerAt >= 0 && markerAt < limit {
		return redacted[:markerAt] + secret.Marker
	}
	return redacted[:limit]
}

const usage = `helios - AI-first Docker/compute orchestrator

Usage:
  helios <command> [options]

Commands:
  validate <manifest>           Validate a cluster manifest file
  plan <current> <desired>      Show execution plan between two manifests
  graph <manifest>              Show the service dependency graph (--infra for expanded, --dot for Graphviz)
  up <bootstrap-manifest>       Bootstrap the helios cluster infrastructure
  down <manifest>               Stop and teardown a running cluster
  apply <manifest>              Submit a workload manifest to a running cluster
  ops <manifest> [op-id]        List operations or show operation detail (requires running cluster)
  status <manifest>             Show cluster status via the leader
  convergence <manifest>        Show desired vs observed state convergence (requires running cluster)

Variable Options (apply to all commands that read manifests):
  -var 'key=value'              Set a variable value (can be repeated)
  -var-file <path>              Load variable values from an .hevars file (can be repeated)

Variables are also loaded from:
  - *.auto.hevars files in the manifest directory (alphabetical order)
  - HE_VAR_<name> environment variables (name is lowercased)

Precedence (highest to lowest): -var flag, HE_VAR_ env, -var-file, *.auto.hevars, default
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	varFlags, varFileFlags, remaining := parseVarFlags(args)

	var err error
	switch cmd {
	case "validate":
		err = runValidate(remaining, varFlags, varFileFlags)
	case "plan":
		err = runPlan(remaining, varFlags, varFileFlags)
	case "graph":
		err = runGraph(remaining, varFlags, varFileFlags)
	case "up":
		err = runUp(remaining, varFlags, varFileFlags)
	case "down":
		err = runDown(remaining, varFlags, varFileFlags)
	case "apply":
		err = runApply(remaining, varFlags, varFileFlags)
	case "ops":
		err = runOps(remaining, varFlags, varFileFlags)
	case "status":
		err = runStatus(remaining, varFlags, varFileFlags)
	case "convergence":
		err = runConvergence(remaining, varFlags, varFileFlags)
	case "help", "-h", "--help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		fmt.Print(usage)
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", cliRedact(err.Error()))
		os.Exit(1)
	}
}

func parseVarFlags(args []string) (vars []string, varFiles []string, remaining []string) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-var" && i+1 < len(args):
			vars = append(vars, args[i+1])
			i++
		case strings.HasPrefix(args[i], "-var="):
			vars = append(vars, strings.TrimPrefix(args[i], "-var="))
		case args[i] == "-var-file" && i+1 < len(args):
			varFiles = append(varFiles, args[i+1])
			i++
		case strings.HasPrefix(args[i], "-var-file="):
			varFiles = append(varFiles, strings.TrimPrefix(args[i], "-var-file="))
		default:
			remaining = append(remaining, args[i])
		}
	}
	return
}

func buildOverrides(manifestPath string, varFlags []string, varFileFlags []string) ([]map[string]cty.Value, error) {
	var layers []map[string]cty.Value

	autoFiles, _ := filepath.Glob(filepath.Join(filepath.Dir(manifestPath), "*.auto.hevars"))
	sort.Strings(autoFiles)
	for _, f := range autoFiles {
		vals, err := eval.LoadVarFile(f)
		if err != nil {
			return nil, err
		}
		layers = append(layers, vals)
	}

	for _, f := range varFileFlags {
		vals, err := eval.LoadVarFile(f)
		if err != nil {
			return nil, err
		}
		layers = append(layers, vals)
	}

	envVars := eval.CollectEnvVars()
	if len(envVars) > 0 {
		layers = append(layers, envVars)
	}

	if len(varFlags) > 0 {
		cliVars := map[string]cty.Value{}
		for _, v := range varFlags {
			k, val, ok := strings.Cut(v, "=")
			if !ok {
				return nil, fmt.Errorf("invalid -var format %q, expected key=value", v)
			}
			cliVars[k] = cty.StringVal(val)
		}
		layers = append(layers, cliVars)
	}

	return layers, nil
}

func loadManifest(path string, varFlags []string, varFileFlags []string) (*model.HManifest, error) {
	overrides, err := buildOverrides(path, varFlags, varFileFlags)
	if err != nil {
		return nil, fmt.Errorf("loading variables: %w", err)
	}
	manifest, err := model.ReadManifestFile(path, overrides...)
	if err != nil {
		return nil, fmt.Errorf("reading manifest %s: %w", path, err)
	}
	return manifest, nil
}

func clusterFromManifest(manifest *model.HManifest) (*model.HCluster, error) {
	if _, err := manifest.IsValid(); err != nil {
		return nil, err
	}
	if len(manifest.Clusters) == 0 {
		return nil, fmt.Errorf("manifest contains no clusters")
	}
	if _, err := manifest.Clusters[0].IsValid(); err != nil {
		return nil, err
	}
	return &manifest.Clusters[0], nil
}

func runValidate(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: helios validate <manifest>")
	}

	manifest, err := loadManifest(args[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}

	cluster, err := clusterFromManifest(manifest)
	if err != nil {
		return err
	}

	if _, err := cluster.IsValid(); err != nil {
		return fmt.Errorf("cluster %q is invalid: %w", cluster.Name, err)
	}

	fmt.Printf("cluster %q is valid (%d services)\n", cluster.Name, len(cluster.Services))

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SERVICE\tIMAGE\tBUILD\tDEPENDS ON")
	for _, svc := range cluster.Services {
		img := svc.Image
		build := "-"
		if svc.Build != nil {
			img = "-"
			build = svc.Build.Dockerfile
		}
		deps := "-"
		if len(svc.DependsOn) > 0 {
			deps = strings.Join(svc.DependsOn, ", ")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", svc.Name, img, build, deps)
	}
	w.Flush()

	return nil
}

func runGraph(args []string, varFlags []string, varFileFlags []string) error {
	showInfra := false
	showDot := false
	var filtered []string
	for _, a := range args {
		switch a {
		case "--infra":
			showInfra = true
		case "--dot":
			showDot = true
		default:
			filtered = append(filtered, a)
		}
	}

	if len(filtered) < 1 {
		return fmt.Errorf("usage: helios graph [--infra] [--dot] <manifest>")
	}

	manifest, err := loadManifest(filtered[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}

	cluster, err := clusterFromManifest(manifest)
	if err != nil {
		return err
	}

	if _, err := cluster.IsValid(); err != nil {
		return fmt.Errorf("cluster %q is invalid: %w", cluster.Name, err)
	}

	if showInfra {
		return runInfraGraph(cluster, showDot)
	}

	deps := make(map[string][]string, len(cluster.Services))
	for _, svc := range cluster.Services {
		deps[svc.Name] = svc.DependsOn
	}

	topo, err := graph.New(deps)
	if err != nil {
		return fmt.Errorf("building topology: %w", err)
	}

	levels, err := topo.Levels()
	if err != nil {
		return fmt.Errorf("computing levels: %w", err)
	}

	fmt.Printf("cluster %q dependency graph (%d services, %d levels):\n\n", cluster.Name, len(cluster.Services), len(levels))
	for i, level := range levels {
		fmt.Printf("  level %d: %s\n", i, strings.Join(level, ", "))
	}

	return nil
}

func runInfraGraph(cluster *model.HCluster, dot bool) error {
	desired := model.NewDesiredState(*cluster)

	reg := infra.NewExpanderRegistry()
	reg.Register(infra.NewDockerExpander())
	reg.Register(awsprov.NewAWSExpander())

	expanded, err := infra.ExpandServices(desired, reg)
	if err != nil {
		return fmt.Errorf("expanding services: %w", err)
	}

	ig := infra.BuildInfraGraph(expanded)
	if ig.Err != nil {
		return fmt.Errorf("infrastructure graph is invalid: %w", ig.Err)
	}

	if dot {
		fmt.Print(ig.RenderDOT())
	} else {
		fmt.Print(ig.RenderText())
	}
	return nil
}

func runPlan(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: helios plan <current-manifest> <desired-manifest>")
	}

	current, err := loadDesiredStateForCLI(args[0], varFlags, varFileFlags)
	if err != nil {
		return fmt.Errorf("current: %w", err)
	}
	desired, err := loadDesiredStateForCLI(args[1], varFlags, varFileFlags)
	if err != nil {
		return fmt.Errorf("desired: %w", err)
	}
	if current.ClusterName != desired.ClusterName {
		return fmt.Errorf("current cluster %q does not match desired cluster %q", current.ClusterName, desired.ClusterName)
	}

	binding, err := bindDesiredSnapshot(desired)
	if err != nil {
		return err
	}

	cc, err := requireConsulForApply()
	if err != nil {
		return err
	}
	client, err := newApplyClient(cc, desired.ClusterName)
	if err != nil {
		return err
	}
	defer client.Shutdown()

	planResp, err := leaderRequest(client, desired.ClusterName, binding.planRequest())
	if err != nil {
		return fmt.Errorf("requesting plan: %w", err)
	}
	plan, err := decodePlanResponse(planResp)
	if err != nil {
		return err
	}
	if err := validatePlanResponse(plan, binding.revision, binding.digest); err != nil {
		return err
	}

	renderPlan(plan)
	return nil
}

type cliRegistrar struct {
	ctrl *consul.ConsulController
}

func (a *cliRegistrar) RegisterService(reg core.ServiceRegistration) error {
	cr := consul.ServiceRegistration{
		ID:      reg.ID,
		Name:    reg.Name,
		Address: reg.Address,
		Port:    reg.Port,
		Tags:    reg.Tags,
		Meta:    reg.Meta,
	}
	for _, hc := range reg.Healthchecks {
		cr.Healthchecks = append(cr.Healthchecks, consul.ServiceHealthcheck{
			Name:                   hc.Name,
			Interval:               hc.Interval,
			Timeout:                hc.Timeout,
			HTTP:                   hc.HTTP,
			Method:                 hc.Method,
			TCP:                    hc.TCP,
			UDP:                    hc.UDP,
			GRPC:                   hc.GRPC,
			GRPCUseTLS:             hc.GRPCUseTLS,
			Args:                   hc.Args,
			DockerContainerID:      hc.DockerContainerID,
			Shell:                  hc.Shell,
			TLSSkipVerify:          hc.TLSSkipVerify,
			SuccessBeforePassing:   hc.SuccessBeforePassing,
			FailuresBeforeCritical: hc.FailuresBeforeCritical,
			DeregisterAfter:        hc.DeregisterAfter,
		})
	}
	if reg.Connect != nil {
		cc := &consul.ConnectConfig{}
		for _, u := range reg.Connect.Upstreams {
			cc.Upstreams = append(cc.Upstreams, consul.Upstream{
				DestinationName: u.DestinationName,
				LocalBindPort:   u.LocalBindPort,
			})
		}
		cr.Connect = cc
	}
	return a.ctrl.RegisterService(cr)
}

func (a *cliRegistrar) DeregisterService(serviceID string) error {
	return a.ctrl.DeregisterService(serviceID)
}

func initConsul() *consul.ConsulController {
	cc, err := consul.NewConsulController()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: consul unavailable (%s)\n", err)
		return nil
	}
	if !cc.IsAvailable() {
		fmt.Fprintf(os.Stderr, "warning: consul unreachable\n")
		return nil
	}
	return cc
}

var newProviderRegistry provider.RegistryFactory = provider.NewDefaultRegistry

func newCoreService(cluster *model.HCluster, cc *consul.ConsulController) (core.CoreService, error) {
	ctx := context.Background()
	registry, err := provider.NewRegistryFromFactory(ctx, newProviderRegistry)
	if err != nil {
		return core.CoreService{}, err
	}
	cs := core.NewCoreService(ctx, core.CoreArgs{
		Conf:      cluster,
		Registry:  registry,
		Expanders: provider.NewDefaultExpanderRegistry(),
	})
	if cc != nil {
		cs.SetRegistrar(&cliRegistrar{ctrl: cc})
	}
	return cs, nil
}

func initStateStore(cc *consul.ConsulController) model.StateStore {
	if cc == nil {
		fmt.Fprintf(os.Stderr, "warning: no consul, falling back to file state\n")
		return model.NewFileStateStore()
	}
	return cc.StateStore()
}

func saveState(store model.StateStore, state *model.ClusterState, nodes []*compute.Node) error {
	state.UpdateNodes(nodes)
	if err := store.Save(state); err != nil {
		return fmt.Errorf("saving cluster state: %w", err)
	}
	return nil
}

func teardownCluster(ctx context.Context, cs core.CoreService) error {
	if err := cs.TeardownCluster(ctx); err != nil {
		return fmt.Errorf("tearing down cluster: %w", err)
	}
	return nil
}

func teardownAndPersistClusterState(ctx context.Context, cs core.CoreService, store model.StateStore, state *model.ClusterState) error {
	teardownError := teardownCluster(ctx, cs)
	if teardownError == nil {
		return nil
	}
	if saveErr := saveState(store, state, cs.GetNodes()); saveErr != nil {
		return fmt.Errorf("%w; saving partial teardown state for retry: %v", teardownError, saveErr)
	}
	return fmt.Errorf("%w; partial teardown state saved for retry", teardownError)
}

func cleanObjectTmpDir() {
	os.RemoveAll(filepath.Join(".helios", "tmp"))
}

func runUp(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: helios up <bootstrap-manifest>")
	}

	cleanObjectTmpDir()

	manifest, err := loadManifest(args[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}

	cluster, err := clusterFromManifest(manifest)
	if err != nil {
		return err
	}

	ctx := context.Background()
	cc := initConsul()

	cs, err := newCoreService(cluster, cc)
	if err != nil {
		return err
	}

	fmt.Printf("Creating bootstrap cluster %q...\n", cluster.Name)
	if err := cs.CreateCluster(ctx); err != nil {
		return fmt.Errorf("creating bootstrap cluster: %w", err)
	}

	fmt.Printf("Starting bootstrap cluster %q...\n", cluster.Name)
	if err := cs.StartCluster(ctx); err != nil {
		return fmt.Errorf("starting bootstrap cluster: %w", err)
	}

	bootstrapName := cluster.Services[0].Name
	fmt.Printf("Waiting for %s to complete...\n", bootstrapName)
	exitCode, err := cs.WaitForNodeExit(ctx, bootstrapName)
	if err != nil {
		return fmt.Errorf("waiting for bootstrap: %w", err)
	}
	if exitCode != 0 {
		return fmt.Errorf("bootstrap exited with code %d — check logs: docker logs %s", exitCode, bootstrapName)
	}

	fmt.Printf("Bootstrap complete. Tearing down ephemeral cluster...\n")
	if err := cs.TeardownCluster(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "warning: bootstrap teardown: %s\n", err)
	}

	fmt.Printf("Cluster is running.\n")
	return nil
}

func runDown(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: helios down <manifest>")
	}

	manifest, err := loadManifest(args[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}

	cluster, err := clusterFromManifest(manifest)
	if err != nil {
		return err
	}

	cc, err := requireConsulForDown()
	if err != nil {
		return fmt.Errorf("connecting to cluster leader for teardown: %w", err)
	}
	leaderCluster, err := leaderClusterForDown(cc, cluster.Name)
	if err != nil {
		return err
	}
	client, err := newDownClient(cc, leaderCluster, cluster.Name)
	if err != nil {
		return fmt.Errorf("connecting to cluster leader for teardown: %w", err)
	}
	defer client.Shutdown()

	resp, err := leaderRequest(client, cluster.Name, &pb.TeardownClusterRequest{})
	if err != nil {
		return fmt.Errorf("requesting teardown: %w", err)
	}
	result, ok := resp.(*pb.OperationResponse)
	if !ok {
		return fmt.Errorf("unexpected response type: %T", resp)
	}
	if !result.Success {
		if result.Error == "" {
			result.Error = "leader rejected teardown"
		}
		return fmt.Errorf("tearing down cluster: %s", result.Error)
	}

	cleanObjectTmpDir()

	fmt.Printf("Cluster %q is down\n", cluster.Name)
	return nil
}

func initClusterClient(cc *consul.ConsulController, clusterName string, networkCluster ...string) (*actorCtrl.ActorSysController, error) {
	if cc == nil {
		return nil, fmt.Errorf("consul not available — cannot connect to cluster")
	}

	networkName := clusterName
	if len(networkCluster) > 0 && networkCluster[0] != "" {
		networkName = networkCluster[0]
	}
	endpoint, err := resolveCLIClientEndpoint(context.Background(), networkName, os.Getenv, newDockerNetworkInspector, net.InterfaceAddrs, reserveCLIPort)
	if err != nil {
		return nil, err
	}

	client, err := actorCtrl.NewActorClientController(&actorCtrl.ClientConfig{
		Consul:         cc,
		Name:           clusterName,
		Host:           endpoint.BindHost,
		Port:           endpoint.BindPort,
		AdvertisedHost: endpoint.AdvertisedHost,
	})
	if err != nil {
		return nil, fmt.Errorf("creating cluster client: %w", err)
	}
	client.StartClient()
	time.Sleep(2 * time.Second)
	return client, nil
}

type requestClient interface {
	Request(identity, kind string, msg interface{}, opts ...cluster.GrainCallOption) (interface{}, error)
}

type applyClient interface {
	requestClient
	Shutdown()
}

var (
	requireConsulForApply = requireConsul
	newApplyClient        = func(cc *consul.ConsulController, clusterName string) (applyClient, error) {
		return initClusterClient(cc, clusterName)
	}
	requireConsulForDown = requireConsul
	newDownClient        = func(cc *consul.ConsulController, clusterName string, networkCluster string) (applyClient, error) {
		return initClusterClient(cc, clusterName, networkCluster)
	}
	leaderClusterForDown = func(cc *consul.ConsulController, clusterName string) (string, error) {
		if cc == nil {
			return clusterName, nil
		}
		services, err := cc.CatalogServices()
		if err != nil {
			return "", fmt.Errorf("discovering leader cluster: %w", err)
		}
		return resolveLeaderCluster(clusterName, services)
	}
)

// resolveLeaderCluster maps the manifest cluster to the Proto.Actor cluster
// where leader grains are actually registered. LeaderConfig.ClusterName is a
// coordination name (default "helios") and need not equal the manifest's
// cluster name. Prefer a same-named leader service, then a single registered
// leader service, then the manifest name for compatibility.
func resolveLeaderCluster(manifestCluster string, services map[string][]string) (string, error) {
	hasLeader := func(tags []string) bool {
		for _, tag := range tags {
			if tag == "Leader" {
				return true
			}
		}
		return false
	}

	if tags, ok := services[manifestCluster]; ok && hasLeader(tags) {
		return manifestCluster, nil
	}

	var candidates []string
	for name, tags := range services {
		if hasLeader(tags) {
			candidates = append(candidates, name)
		}
	}
	sort.Strings(candidates)

	switch len(candidates) {
	case 0:
		return manifestCluster, nil
	case 1:
		return candidates[0], nil
	default:
		return "", fmt.Errorf("multiple leader clusters registered in consul (%s); cannot resolve leader for cluster %q", strings.Join(candidates, ", "), manifestCluster)
	}
}

func leaderRequest(client requestClient, clusterName string, msg interface{}) (interface{}, error) {
	return client.Request(clusterName, "Leader", msg, cluster.WithTimeout(10*time.Second))
}

func runOps(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: helios ops <manifest> [operation-id]")
	}

	manifest, err := loadManifest(args[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}

	clstr, err := clusterFromManifest(manifest)
	if err != nil {
		return err
	}

	cc, err := requireConsul()
	if err != nil {
		return err
	}
	client, err := initClusterClient(cc, clstr.Name)
	if err != nil {
		return err
	}
	defer client.Shutdown()

	if len(args) >= 2 {
		return runOpsDetail(client, clstr.Name, args[1])
	}
	return runOpsList(client, clstr.Name)
}

func runOpsList(client requestClient, clusterName string) error {
	resp, err := leaderRequest(client, clusterName, &pb.ListOperationsRequest{ClusterName: clusterName})
	if err != nil {
		return sanitizeCLIError(fmt.Errorf("listing operations: %w", err))
	}

	list, ok := resp.(*pb.ListOperationsResponse)
	if !ok {
		return fmt.Errorf("unexpected response type: %T", resp)
	}
	return renderOpsList(os.Stdout, list)
}

func renderOpsList(w io.Writer, list *pb.ListOperationsResponse) error {
	if list == nil || len(list.Operations) == 0 {
		fmt.Fprintln(w, "No operations found.")
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTYPE\tSTATUS\tREVISION\tTASKS\tCREATED")
	for _, op := range list.Operations {
		id := truncateRedacted(op.Id, 8)
		rev := truncateRedacted(op.Revision, 8)
		tasks := fmt.Sprintf("%d/%d", op.SucceededTasks, op.TotalTasks)
		if op.FailedTasks > 0 {
			tasks += fmt.Sprintf(" (%d failed)", op.FailedTasks)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", id, cliRedact(op.Type), cliRedact(op.Status), rev, tasks, cliRedact(op.CreatedAt))
	}
	tw.Flush()

	return nil
}

func runOpsDetail(client requestClient, clusterName string, opID string) error {
	resp, err := leaderRequest(client, clusterName, &pb.GetOperationRequest{OperationId: opID})
	if err != nil {
		return sanitizeCLIError(fmt.Errorf("getting operation: %w", err))
	}

	detail, ok := resp.(*pb.GetOperationResponse)
	if !ok {
		return fmt.Errorf("unexpected response type: %T", resp)
	}
	return renderOpsDetail(os.Stdout, detail)
}

func renderOpsDetail(w io.Writer, detail *pb.GetOperationResponse) error {
	if detail == nil {
		return fmt.Errorf("empty operation response")
	}
	if detail.Error != "" {
		return fmt.Errorf("%s", cliRedact(detail.Error))
	}

	op := detail.Operation
	if op == nil {
		return fmt.Errorf("operation detail missing")
	}
	fmt.Fprintf(w, "Operation: %s\n", cliRedact(op.Id))
	fmt.Fprintf(w, "Cluster:   %s\n", cliRedact(op.ClusterName))
	fmt.Fprintf(w, "Type:      %s\n", cliRedact(op.Type))
	fmt.Fprintf(w, "Status:    %s\n", cliRedact(op.Status))
	fmt.Fprintf(w, "Revision:  %s\n", cliRedact(op.Revision))
	fmt.Fprintf(w, "Created:   %s\n", cliRedact(op.CreatedAt))
	if op.StartedAt != "" {
		fmt.Fprintf(w, "Started:   %s\n", cliRedact(op.StartedAt))
	}
	if op.CompletedAt != "" {
		fmt.Fprintf(w, "Completed: %s\n", cliRedact(op.CompletedAt))
	}
	if op.FencingToken != "" && op.FencingToken != "0" {
		fmt.Fprintf(w, "Fencing:   %s\n", cliRedact(op.FencingToken))
	}
	if op.Recovery != nil {
		fmt.Fprintf(w, "Recovery:  %s\n", cliRedact(op.Recovery.Action))
		if op.Recovery.Generation > 0 {
			fmt.Fprintf(w, "Generation: %d\n", op.Recovery.Generation)
		}
		if op.Recovery.PreviousOperationId != "" {
			fmt.Fprintf(w, "Previous:  %s/%d\n", cliRedact(op.Recovery.PreviousOperationId), op.Recovery.PreviousFencingToken)
		}
		if op.Recovery.RecoveredAt != "" {
			fmt.Fprintf(w, "Recovered: %s\n", cliRedact(op.Recovery.RecoveredAt))
		}
	}

	if len(op.Tasks) > 0 {
		fmt.Fprintf(w, "\nTasks (%d):\n", len(op.Tasks))
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  RESOURCE\tACTION\tSTATUS\tATTEMPTS\tPROVIDER ID\tERROR")
		for _, t := range op.Tasks {
			provID := truncateRedacted(t.ProviderId, 12)
			errMsg := truncateRedacted(t.Error, 40)
			if len(cliRedact(t.Error)) > 40 && !strings.HasSuffix(errMsg, secret.Marker) {
				errMsg += "..."
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%s\t%s\n",
				cliRedact(t.ResourceName), cliRedact(t.Action), cliRedact(t.Status), t.Attempts, provID, errMsg)
		}
		tw.Flush()
	}

	return nil
}

func runStatus(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: helios status <manifest>")
	}

	manifest, err := loadManifest(args[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}

	clstr, err := clusterFromManifest(manifest)
	if err != nil {
		return err
	}

	cc, err := requireConsul()
	if err != nil {
		return err
	}
	client, err := initClusterClient(cc, clstr.Name)
	if err != nil {
		return err
	}
	defer client.Shutdown()

	resp, err := leaderRequest(client, clstr.Name, &pb.ClusterStatusRequest{})
	if err != nil {
		return fmt.Errorf("requesting cluster status: %w", err)
	}

	status, ok := resp.(*pb.ClusterStatusResponse)
	if !ok {
		return fmt.Errorf("unexpected response type: %T", resp)
	}

	printClusterStatus(os.Stdout, status)
	return nil
}

func printClusterStatus(w io.Writer, status *pb.ClusterStatusResponse) {
	if !status.Ready {
		fmt.Fprintln(w, "Status: Not Ready")
		if status.ReadinessReason != "" {
			fmt.Fprintf(w, "Reason: %s\n", status.ReadinessReason)
		}
		if status.ReadinessMessage != "" {
			fmt.Fprintf(w, "Message: %s\n", status.ReadinessMessage)
		}
	}
	if status.ClusterName != "" {
		fmt.Fprintf(w, "Cluster: %s\n", status.ClusterName)
	}
	if status.Network != "" {
		fmt.Fprintf(w, "Network: %s\n", status.Network)
	}
	if status.Ready {
		fmt.Fprintf(w, "Nodes:   %d\n", len(status.Nodes))
	}
	if retention := status.DesiredRetention; retention != nil {
		fmt.Fprintf(w, "Desired Revisions: %d (retention %d)\n", retention.RetainedRevisions, retention.ConfiguredRetention)
		if retention.PruneRunsTotal > 0 {
			fmt.Fprintf(w, "Prune Runs: %d, Pruned Revisions: %d\n", retention.PruneRunsTotal, retention.PrunedRevisionsTotal)
		}
		if retention.PruneFailuresTotal > 0 {
			fmt.Fprintf(w, "Prune Failures: %d\n", retention.PruneFailuresTotal)
		}
		if retention.LastPruneError != "" {
			fmt.Fprintf(w, "Last Prune Error: %s\n", retention.LastPruneError)
		}
		if retention.StatusError != "" {
			fmt.Fprintf(w, "Retention Status Error: %s\n", retention.StatusError)
		}
	}
	fmt.Fprintln(w)

	if len(status.Nodes) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tID\tSTATUS")
	for _, n := range status.Nodes {
		id := n.Id
		if len(id) > 12 {
			id = id[:12]
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", n.Name, id, n.Status)
	}
	tw.Flush()
}

func runConvergence(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: helios convergence <manifest>")
	}

	manifest, err := loadManifest(args[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}

	clstr, err := clusterFromManifest(manifest)
	if err != nil {
		return err
	}

	cc, err := requireConsul()
	if err != nil {
		return err
	}
	client, err := initClusterClient(cc, clstr.Name)
	if err != nil {
		return err
	}
	defer client.Shutdown()

	resp, err := leaderRequest(client, clstr.Name, &pb.ConvergenceRequest{ClusterName: clstr.Name})
	if err != nil {
		return fmt.Errorf("requesting convergence: %w", err)
	}

	conv, ok := resp.(*pb.ConvergenceResponse)
	if !ok {
		return fmt.Errorf("unexpected response type: %T", resp)
	}

	if conv.Error != "" {
		return fmt.Errorf("%s", conv.Error)
	}

	fmt.Printf("Cluster: %s\n", conv.ClusterName)
	fmt.Printf("Desired Revision: %s\n", conv.DesiredRevision)
	fmt.Printf("Status: %s\n", conv.Status)

	if conv.ObservationError != "" {
		fmt.Printf("Observation Error: %s\n", conv.ObservationError)
	}
	if conv.ObservationTime != "" {
		fmt.Printf("Last Observation: %s\n", conv.ObservationTime)
	}

	if conv.Summary != nil {
		s := conv.Summary
		fmt.Printf("\nResources: %d total, %d converged, %d missing, %d changed, %d unhealthy, %d orphaned, %d unknown",
			s.Total, s.Converged, s.Missing, s.Changed, s.Unhealthy, s.Orphaned, s.Unknown)
		if s.Stale > 0 {
			fmt.Printf(" (%d stale)", s.Stale)
		}
		fmt.Println()
	}

	if len(conv.Resources) > 0 {
		fmt.Println()
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "RESOURCE\tSTATUS\tPROVIDER\tHEALTH\tPROVIDER ID\tFLAGS")
		for _, r := range conv.Resources {
			flags := ""
			if r.Stale {
				flags = "stale"
			}
			health := r.Health
			if health == "" || health == "unknown" {
				health = "-"
			}
			provID := r.ProviderId
			if provID == "" {
				provID = "-"
			} else if len(provID) > 12 {
				provID = provID[:12]
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
				r.Name, r.Status, r.Provider, health, provID, flags)
		}
		w.Flush()

		// Show errors separately if any exist.
		for _, r := range conv.Resources {
			if r.Error != "" {
				fmt.Printf("\n  %s: %s\n", r.Name, r.Error)
			}
		}
	}

	return nil
}

func requireConsul() (*consul.ConsulController, error) {
	cc, err := consul.NewConsulController()
	if err != nil {
		return nil, fmt.Errorf("consul unavailable: %w", err)
	}
	if !cc.IsAvailable() {
		return nil, fmt.Errorf("consul unreachable — is the helios cluster running?")
	}
	return cc, nil
}

func runApply(args []string, varFlags []string, varFileFlags []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: helios apply <manifest>")
	}

	desired, err := loadDesiredStateForCLI(args[0], varFlags, varFileFlags)
	if err != nil {
		return err
	}
	binding, err := bindDesiredSnapshot(desired)
	if err != nil {
		return err
	}

	cc, err := requireConsulForApply()
	if err != nil {
		return err
	}
	client, err := newApplyClient(cc, desired.ClusterName)
	if err != nil {
		return err
	}
	defer client.Shutdown()

	// Bind planning and apply to one immutable snapshot. The leader must not
	// re-read the manifest: doing so loses CLI variable overrides and can apply
	// a different configuration than the one just reviewed. Requests omit
	// manifest_path so an older leader cannot fall back to its local manifest.
	planResp, err := leaderRequest(client, desired.ClusterName, binding.planRequest())
	if err != nil {
		return fmt.Errorf("requesting plan: %w", err)
	}

	plan, err := decodePlanResponse(planResp)
	if err != nil {
		return err
	}
	if err := validatePlanResponse(plan, binding.revision, binding.digest); err != nil {
		return err
	}

	renderPlan(plan)
	if !plan.HasChanges {
		return nil
	}

	fmt.Printf("\nApplying changes to cluster %q...\n", desired.ClusterName)
	applyResp, err := leaderRequest(client, desired.ClusterName, binding.applyRequest())
	if err != nil {
		return fmt.Errorf("applying plan: %w", err)
	}

	result, err := decodeApplyResponse(applyResp)
	if err != nil {
		return err
	}

	if !result.Success {
		return fmt.Errorf("apply failed: %s", result.Error)
	}
	if err := validateApplyResponse(result, binding.revision, binding.digest); err != nil {
		return err
	}

	fmt.Printf("Cluster %q updated successfully\n", desired.ClusterName)
	return nil
}

func decodePlanResponse(resp interface{}) (*pb.PlanUpdateResponse, error) {
	plan, ok := resp.(*pb.PlanUpdateResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type: %T", resp)
	}
	return plan, nil
}

func decodeApplyResponse(resp interface{}) (*pb.OperationResponse, error) {
	result, ok := resp.(*pb.OperationResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type: %T", resp)
	}
	return result, nil
}

func configureCLIRedactorFromCluster(cluster *model.HCluster) {
	if cluster == nil {
		return
	}
	if cliSecretRedactor == nil {
		cliSecretRedactor = secret.NewRedactor()
	}
	for _, svc := range cluster.Services {
		for key, value := range svc.Environment {
			if value != "" && secret.IsSensitiveKey(key) && !secret.IsVaultReference(value) {
				cliSecretRedactor.Add(value)
			}
		}
		if svc.Build != nil {
			for key, value := range svc.Build.Args {
				if value != "" && secret.IsSensitiveKey(key) && !secret.IsVaultReference(value) {
					cliSecretRedactor.Add(value)
				}
			}
		}
	}
}

type snapshotBinding struct {
	snapshot []byte
	revision string
	digest   string
}

func loadDesiredStateForCLI(path string, varFlags []string, varFileFlags []string) (*model.DesiredState, error) {
	manifest, err := loadManifest(path, varFlags, varFileFlags)
	if err != nil {
		return nil, err
	}
	cluster, err := clusterFromManifest(manifest)
	if err != nil {
		return nil, err
	}
	configureCLIRedactorFromCluster(cluster)
	return model.NewDesiredState(*cluster), nil
}

func bindDesiredSnapshot(desired *model.DesiredState) (snapshotBinding, error) {
	snapshot, err := desiredSnapshot(desired)
	if err != nil {
		return snapshotBinding{}, err
	}
	return snapshotBinding{
		snapshot: snapshot,
		revision: desired.Revision,
		digest:   snapshotDigest(snapshot),
	}, nil
}

func (b snapshotBinding) planRequest() *pb.PlanUpdateRequest {
	return &pb.PlanUpdateRequest{
		DesiredState:    b.snapshot,
		DesiredRevision: b.revision,
		SnapshotSha256:  b.digest,
	}
}

func (b snapshotBinding) applyRequest() *pb.ApplyPlanRequest {
	return &pb.ApplyPlanRequest{
		DesiredState:    b.snapshot,
		DesiredRevision: b.revision,
		SnapshotSha256:  b.digest,
	}
}

func desiredSnapshot(desired *model.DesiredState) ([]byte, error) {
	if desired == nil {
		return nil, fmt.Errorf("desired state is nil")
	}
	snapshot, err := desired.Marshal()
	if err != nil {
		return nil, fmt.Errorf("encoding desired state: %w", err)
	}
	return snapshot, nil
}

func snapshotDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validateApplyResponse(result *pb.OperationResponse, expectedRevision, expectedDigest string) error {
	if result == nil {
		return fmt.Errorf("apply failed: empty response from leader")
	}
	// An older leader does not understand snapshot binding and may have applied
	// its local manifest instead. Fail closed rather than report success for the
	// reviewed snapshot.
	if result.DesiredRevision == "" {
		return fmt.Errorf("apply failed: leader did not confirm the applied desired revision")
	}
	if expectedRevision != "" && result.DesiredRevision != expectedRevision {
		return fmt.Errorf("apply revision mismatch: requested %q, leader applied %q", expectedRevision, result.DesiredRevision)
	}
	if result.SnapshotSha256 == "" {
		return fmt.Errorf("apply failed: leader did not return an applied snapshot digest")
	}
	if expectedDigest != "" && result.SnapshotSha256 != expectedDigest {
		return fmt.Errorf("apply snapshot mismatch: requested %q, leader applied %q", expectedDigest, result.SnapshotSha256)
	}
	return nil
}

func validatePlanResponse(plan *pb.PlanUpdateResponse, expectedRevision, expectedDigest string) error {
	if plan == nil {
		return fmt.Errorf("planning failed: empty response from leader")
	}
	if plan.Error != "" {
		return fmt.Errorf("planning failed: %s", plan.Error)
	}
	if plan.DesiredRevision == "" {
		return fmt.Errorf("planning failed: leader did not return a desired revision")
	}
	if expectedRevision != "" && plan.DesiredRevision != expectedRevision {
		return fmt.Errorf("planning revision mismatch: requested %q, leader planned %q", expectedRevision, plan.DesiredRevision)
	}
	if plan.SnapshotSha256 == "" {
		return fmt.Errorf("planning failed: leader did not return a snapshot digest")
	}
	if expectedDigest != "" && plan.SnapshotSha256 != expectedDigest {
		return fmt.Errorf("planning snapshot mismatch: requested %q, leader planned %q", expectedDigest, plan.SnapshotSha256)
	}
	return nil
}

func renderPlan(plan *pb.PlanUpdateResponse) {
	if planIsCleanNoop(plan) {
		fmt.Println("No changes detected. Cluster is up to date.")
		return
	}

	fmt.Printf("Plan: %s\n\n", cliRedact(plan.Summary))

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "LEVEL\tSERVICE\tOP\tREASON")
	for _, action := range plan.Actions {
		reason := action.Reason
		if reason == "" {
			reason = "-"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", action.Level, cliRedact(action.Name), cliRedact(action.Op), cliRedact(reason))
	}
	w.Flush()
}

func planIsCleanNoop(plan *pb.PlanUpdateResponse) bool {
	if plan == nil || plan.Error != "" || plan.HasChanges {
		return false
	}
	for _, action := range plan.Actions {
		if action.Op != string(infra.InfraOpNoop) {
			return false
		}
	}
	return true
}
