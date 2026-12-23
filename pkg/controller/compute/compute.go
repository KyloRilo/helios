package compute

import (
	"context"
	"fmt"
	"strings"

	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/errors"
)

type Provider string

const (
	ProviderTest   Provider = "test"
	ProviderDocker Provider = "docker"
	ProviderECR    Provider = "ecr"
	ProviderGCR    Provider = "gcr"
)

type NodeAction string

const (
	NodeActionCreate NodeAction = "Create"
	NodeActionStart  NodeAction = "Start"
	NodeActionStop   NodeAction = "Stop"
	NodeActionRemove NodeAction = "Remove"
)

func (n NodeAction) lifecycleOperation() (compute.LifecycleOperation, bool) {
	switch n {
	case NodeActionCreate:
		return compute.LifecycleCreate, true
	case NodeActionStart:
		return compute.LifecycleStart, true
	case NodeActionStop:
		return compute.LifecycleStop, true
	case NodeActionRemove:
		return compute.LifecycleRemove, true
	default:
		return "", false
	}
}

func (n NodeAction) getExpectedStatuses() []compute.Status {
	op, ok := n.lifecycleOperation()
	if !ok {
		return nil
	}
	return compute.LifecycleStatuses(compute.ResContainer, op)
}

func (n NodeAction) getExpectedStatusesForType(rt compute.ResourceType) []compute.Status {
	op, ok := n.lifecycleOperation()
	if !ok {
		return nil
	}
	return compute.LifecycleStatuses(rt, op)
}

func (n NodeAction) isValidStatus(node *compute.Node) bool {
	op, ok := n.lifecycleOperation()
	if !ok {
		return false
	}
	return compute.CanPerformLifecycleOperation(node.EffectiveType(), node.Status, op)
}

func IsValidProvider(p Provider) bool {
	switch p {
	case ProviderDocker, ProviderECR, ProviderGCR:
		return true
	default:
		return false
	}
}

func isValidStatus(n *compute.Node, act NodeAction) error {
	if act.isValidStatus(n) {
		return nil
	}

	return errors.InvalidNodeStatus{
		NodeName:   n.Name,
		NodeStatus: string(n.Status),
		Action:     string(act),
		Expected: func() []string {
			expected := act.getExpectedStatuses()
			strs := make([]string, len(expected))
			for i, s := range expected {
				strs[i] = string(s)
			}
			return strs
		}(),
	}
}

type CtrlShim interface {
	createNetwork(context.Context, string) error
	removeNetwork(context.Context, string) error
	connectNetwork(ctx context.Context, containerNameOrID, networkName string) error
	buildImage(context.Context, *compute.Node) error
	createNode(context.Context, *compute.Node) (string, error)
	startNode(context.Context, *compute.Node) error
	listNodes(context.Context) ([]*compute.Node, error)
	stopNode(context.Context, *compute.Node) error
	removeNode(context.Context, *compute.Node) error
	nodeStatus(context.Context, *compute.Node) (compute.Status, error)
	inspectNode(context.Context, *compute.Node) (*compute.Node, error)
	waitForExit(context.Context, *compute.Node) (int64, error)
}

type ComputeController interface {
	GetProvider() Provider
	CreateNetwork(ctx context.Context, name string) error
	RemoveNetwork(ctx context.Context, name string) error
	ConnectNetwork(ctx context.Context, containerNameOrID, networkName string) error
	BuildImage(ctx context.Context, n *compute.Node) (string, error)
	CreateNode(context.Context, *compute.Node) (string, error)
	StartNode(context.Context, *compute.Node) error
	ListNodes(context.Context) ([]*compute.Node, error)
	StopNode(context.Context, *compute.Node) error
	RemoveNode(context.Context, *compute.Node) error
	NodeStatus(context.Context, *compute.Node) (compute.Status, error)
	InspectNode(context.Context, *compute.Node) (*compute.Node, error)
	WaitForExit(context.Context, *compute.Node) (int64, error)
}

type CompImpl struct {
	CtrlShim
	provider Provider
}

func (c CompImpl) GetProvider() Provider {
	return c.provider
}

func (c CompImpl) CreateNetwork(ctx context.Context, name string) error {
	return c.CtrlShim.createNetwork(ctx, name)
}

func (c CompImpl) RemoveNetwork(ctx context.Context, name string) error {
	return c.CtrlShim.removeNetwork(ctx, name)
}

func (c CompImpl) ConnectNetwork(ctx context.Context, containerNameOrID, networkName string) error {
	return c.CtrlShim.connectNetwork(ctx, containerNameOrID, networkName)
}

func (c CompImpl) BuildImage(ctx context.Context, n *compute.Node) (string, error) {
	if n.Context == nil {
		return "", fmt.Errorf("node %s has no build context", n.Name)
	}
	if err := c.CtrlShim.buildImage(ctx, n); err != nil {
		return "", err
	}
	return n.Image, nil
}

func (c CompImpl) CreateNode(ctx context.Context, n *compute.Node) (string, error) {
	var id string
	var err error

	if err := isValidStatus(n, NodeActionCreate); err != nil {
		return "", err
	}

	if id, err = c.CtrlShim.createNode(ctx, n); err != nil {
		n.Status = compute.Error
		return "", err
	}

	n.Id = id
	n.Status = compute.Created
	return id, nil
}

func (c CompImpl) StartNode(ctx context.Context, n *compute.Node) error {
	if err := isValidStatus(n, NodeActionStart); err != nil {
		return err
	}

	err := c.CtrlShim.startNode(ctx, n)
	if err != nil {
		n.Status = compute.Error
		return err
	}

	n.Status = compute.Up
	return nil
}

func (c CompImpl) ListNodes(ctx context.Context) ([]*compute.Node, error) {
	return c.CtrlShim.listNodes(ctx)
}

func (c CompImpl) StopNode(ctx context.Context, n *compute.Node) error {
	if err := isValidStatus(n, NodeActionStop); err != nil {
		return err
	}

	err := c.CtrlShim.stopNode(ctx, n)
	if err != nil {
		n.Status = compute.Error
		return err
	}

	n.Status = compute.Down
	return nil
}

func (c CompImpl) RemoveNode(ctx context.Context, n *compute.Node) error {
	if err := isValidStatus(n, NodeActionRemove); err != nil {
		return err
	}

	err := c.CtrlShim.removeNode(ctx, n)
	if err != nil {
		n.Status = compute.Error
		return err
	}

	n.Status = compute.Destroyed
	return nil
}

func (c CompImpl) NodeStatus(ctx context.Context, n *compute.Node) (compute.Status, error) {
	return c.CtrlShim.nodeStatus(ctx, n)
}

func (c CompImpl) InspectNode(ctx context.Context, n *compute.Node) (*compute.Node, error) {
	return c.CtrlShim.inspectNode(ctx, n)
}

func (c CompImpl) WaitForExit(ctx context.Context, n *compute.Node) (int64, error) {
	return c.CtrlShim.waitForExit(ctx, n)
}

func isECR(image string) bool {
	return strings.Contains(image, ".dkr.ecr.") &&
		strings.Contains(image, ".amazonaws.com/")
}

func isDockerHub(image string) bool {
	if strings.HasPrefix(image, "docker.io/") {
		return true
	}

	firstSlash := strings.Index(image, "/")
	if firstSlash == -1 {
		return true
	}

	return !strings.Contains(image[:firstSlash], ".")
}

type ControllerArgs struct {
	stub *CtrlShim
	// DockerCreds *DockerCreds
	AwsCreds *AwsCreds
}

func NewComputeController(ctx context.Context, args ControllerArgs) (ComputeController, error) {
	var ctrl CtrlShim
	var err error

	switch {
	case args.stub != nil:
		ctrl, err = *args.stub, nil
	case args.AwsCreds != nil:
		ctrl, err = newAwsCtrl(ctx, *args.AwsCreds)
		if err != nil {
			return nil, err
		}
	default:
		ctrl, err = newDockerCtrl(ctx)
	}

	return CompImpl{CtrlShim: ctrl}, err
}
