package compute

import (
	"context"
	"errors"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

type AwsCreds struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

var (
	ErrLegacyAWSUnsupported  = errors.New("legacy AWS compute controller operation unsupported")
	errInvalidAWSCredentials = errors.New("invalid legacy AWS compute credentials")
)

type AwsCtrl struct{}

var _ CtrlShim = AwsCtrl{}

func legacyAWSUnsupported(operation string) error {
	return fmt.Errorf("%w: %s; use pkg/provider/aws for AWS compute resources", ErrLegacyAWSUnsupported, operation)
}

func (a AwsCtrl) createNetwork(_ context.Context, _ string) error {
	return legacyAWSUnsupported("createNetwork")
}

func (a AwsCtrl) removeNetwork(_ context.Context, _ string) error {
	return legacyAWSUnsupported("removeNetwork")
}

func (a AwsCtrl) connectNetwork(_ context.Context, _, _ string) error {
	return legacyAWSUnsupported("connectNetwork")
}

func (a AwsCtrl) buildImage(_ context.Context, _ *compute.Node) error {
	return legacyAWSUnsupported("buildImage")
}

func (a AwsCtrl) createNode(_ context.Context, _ *compute.Node) (string, error) {
	return "", legacyAWSUnsupported("createNode")
}

func (a AwsCtrl) startNode(_ context.Context, _ *compute.Node) error {
	return legacyAWSUnsupported("startNode")
}

func (a AwsCtrl) listNodes(_ context.Context) ([]*compute.Node, error) {
	return nil, legacyAWSUnsupported("listNodes")
}

func (a AwsCtrl) stopNode(_ context.Context, _ *compute.Node) error {
	return legacyAWSUnsupported("stopNode")
}

func (a AwsCtrl) removeNode(_ context.Context, _ *compute.Node) error {
	return legacyAWSUnsupported("removeNode")
}

func (a AwsCtrl) nodeStatus(_ context.Context, _ *compute.Node) (compute.Status, error) {
	return compute.Status(""), legacyAWSUnsupported("nodeStatus")
}

func (a AwsCtrl) inspectNode(_ context.Context, _ *compute.Node) (*compute.Node, error) {
	return nil, legacyAWSUnsupported("inspectNode")
}

func (a AwsCtrl) waitForExit(_ context.Context, _ *compute.Node) (int64, error) {
	return 0, legacyAWSUnsupported("waitForExit")
}

// newAwsCtrl performs local credential-shape and context validation only; it
// does not create an AWS client or verify credentials over the network.
func newAwsCtrl(ctx context.Context, creds AwsCreds) (CtrlShim, error) {
	hasAccessKey := creds.AccessKeyID != ""
	hasSecretKey := creds.SecretAccessKey != ""
	hasSessionToken := creds.SessionToken != ""

	var validationErr error
	switch {
	case !hasAccessKey && !hasSecretKey && !hasSessionToken:
	case !hasAccessKey && !hasSecretKey && hasSessionToken:
		validationErr = fmt.Errorf("%w: session token requires access key ID and secret access key", errInvalidAWSCredentials)
	case !hasAccessKey:
		validationErr = fmt.Errorf("%w: access key ID is required when secret access key is set", errInvalidAWSCredentials)
	case !hasSecretKey:
		validationErr = fmt.Errorf("%w: secret access key is required when access key ID is set", errInvalidAWSCredentials)
	}
	if validationErr != nil {
		return nil, fmt.Errorf("legacy AWS compute controller initialization: %w", validationErr)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("legacy AWS compute controller initialization: context: %w", err)
	}

	return AwsCtrl{}, nil
}
