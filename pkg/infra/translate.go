package infra

import (
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// ResourceTranslation is the output of translating a DesiredResource into
// provider-specific configuration. It captures what the provider would do
// without executing any provisioning operations.
type ResourceTranslation struct {
	Source       model.ResourceID     `json:"source"`
	Provider     string               `json:"provider"`
	ResourceType compute.ResourceType `json:"resource_type"`
	Node         *compute.Node        `json:"-"`
	Config       map[string]any       `json:"config,omitempty"`
	Warnings     []string             `json:"warnings,omitempty"`
}

// UnsupportedResourceError is returned when a provider cannot translate
// or validate a resource definition.
type UnsupportedResourceError struct {
	Provider     string
	ResourceType compute.ResourceType
	ResourceName string
	Reason       string
}

func (e *UnsupportedResourceError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("provider %q does not support resource %q (type %s): %s",
			e.Provider, e.ResourceName, e.ResourceType, e.Reason)
	}
	return fmt.Sprintf("provider %q does not support resource %q (type %s)",
		e.Provider, e.ResourceName, e.ResourceType)
}

// Translator converts normalized DesiredResource definitions into
// provider-specific configurations. Providers implement this interface
// to establish the translation boundary between construct authoring
// (provider-agnostic) and resource provisioning (provider-specific).
type Translator interface {
	// Translate converts a desired resource into provider-specific
	// configuration without executing any provisioning operations.
	// The returned ResourceTranslation contains the compute.Node ready
	// for lifecycle operations plus any provider-specific config.
	Translate(resource model.DesiredResource) (*ResourceTranslation, error)

	// ValidateResource checks whether a resource definition is valid
	// for this provider. Returns nil if the configuration is supported.
	ValidateResource(resource model.DesiredResource) error
}
