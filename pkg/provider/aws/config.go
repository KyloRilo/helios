package aws

import (
	"context"
	"crypto/tls"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

// Config holds AWS provider configuration.
type Config struct {
	Region          string
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string

	// EndpointURL overrides the default AWS endpoint for all services.
	// Set this to point at the AWS emulator (e.g., "https://127.0.0.1:9297")
	// or any other compatible endpoint for testing.
	EndpointURL string

	// InsecureSkipVerify disables TLS certificate verification.
	// Use only with local emulators that use self-signed certificates.
	InsecureSkipVerify bool
}

func (c Config) loadAWSConfig(ctx context.Context) (aws.Config, error) {
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(c.region()),
	}

	if c.AccessKeyID != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(c.AccessKeyID, c.SecretAccessKey, c.SessionToken),
		))
	}

	if c.InsecureSkipVerify {
		opts = append(opts, awsconfig.WithHTTPClient(&http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
		}))
	}

	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, err
	}

	if c.EndpointURL != "" {
		cfg.BaseEndpoint = aws.String(c.EndpointURL)
	}

	return cfg, nil
}

func (c Config) region() string {
	if c.Region == "" {
		return "us-east-1"
	}
	return c.Region
}

// EmulatorConfig returns a Config pre-configured for the AWS emulator
// running at the default address.
func EmulatorConfig() Config {
	return Config{
		Region:             "us-east-1",
		AccessKeyID:        "test",
		SecretAccessKey:    "test",
		EndpointURL:        "https://127.0.0.1:9297",
		InsecureSkipVerify: true,
	}
}
