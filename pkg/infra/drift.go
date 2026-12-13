package infra

import (
	"sort"

	"github.com/KyloRilo/helios/pkg/model"
)

// DriftField represents a single property that has drifted from desired.
type DriftField struct {
	Field    string `json:"field"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

// ResourceDrift captures all detected drift for a single resource.
type ResourceDrift struct {
	ResourceName string           `json:"resource_name"`
	ResourceID   model.ResourceID `json:"resource_id,omitempty"`
	Provider     string           `json:"provider"`
	Health       string           `json:"health,omitempty"`
	Fields       []DriftField     `json:"fields"`
}

// DriftReport is the result of a drift detection pass. It categorizes every
// desired resource into exactly one bucket: drifted, missing, unknown, or clean.
type DriftReport struct {
	ClusterName string          `json:"cluster_name"`
	Drifted     []ResourceDrift `json:"drifted,omitempty"`
	Missing     []string        `json:"missing,omitempty"`
	Unknown     []string        `json:"unknown,omitempty"`
	Clean       []string        `json:"clean,omitempty"`
}

// HasDrift returns true if any resource has configuration drift.
func (r *DriftReport) HasDrift() bool { return len(r.Drifted) > 0 }

// HasMissing returns true if any desired resource was not found by the provider.
func (r *DriftReport) HasMissing() bool { return len(r.Missing) > 0 }

// HasUnknown returns true if any resource could not be observed.
func (r *DriftReport) HasUnknown() bool { return len(r.Unknown) > 0 }

// DriftedResourceNames returns the names of resources with drift.
func (r *DriftReport) DriftedResourceNames() []string {
	names := make([]string, len(r.Drifted))
	for i, d := range r.Drifted {
		names[i] = d.ResourceName
	}
	return names
}

// DriftComparator defines a provider-specific strategy for comparing desired
// resource configuration against observed attributes. Implementations translate
// between the desired ServiceSpec fields and the provider's Attrs keys.
type DriftComparator interface {
	Compare(desired *model.DesiredResource, observed *model.ObservedResource) []DriftField
}

// DefaultComparator compares observed Attrs against a set of well-known
// ServiceSpec fields. It covers image, command, and other fields that
// providers commonly report.
type DefaultComparator struct{}

func (DefaultComparator) Compare(desired *model.DesiredResource, observed *model.ObservedResource) []DriftField {
	if observed.Attrs == nil {
		return nil
	}

	var fields []DriftField
	check := func(field, expected, attrKey string) {
		if expected == "" {
			return
		}
		actual, exists := observed.Attrs[attrKey]
		if !exists {
			return
		}
		if actual != expected {
			fields = append(fields, DriftField{Field: field, Expected: expected, Actual: actual})
		}
	}

	check("image", desired.Service.Image, "image")
	check("command", desired.Service.Command, "command")
	check("entrypoint", desired.Service.Entrypoint, "entrypoint")
	check("working_dir", desired.Service.WorkingDir, "working_dir")
	check("user", desired.Service.User, "user")
	check("hostname", desired.Service.Hostname, "hostname")
	check("restart", desired.Service.Restart, "restart")

	sort.Slice(fields, func(i, j int) bool { return fields[i].Field < fields[j].Field })
	return fields
}

// DriftDetectorOption configures a DriftDetector.
type DriftDetectorOption func(*DriftDetector)

// WithComparator registers a provider-specific comparator.
func WithComparator(provider string, c DriftComparator) DriftDetectorOption {
	return func(d *DriftDetector) { d.comparators[provider] = c }
}

// DriftDetector compares desired state against observed state to identify
// configuration drift. It is read-only and never mutates infrastructure.
type DriftDetector struct {
	comparators map[string]DriftComparator
	fallback    DriftComparator
}

func NewDriftDetector(opts ...DriftDetectorOption) *DriftDetector {
	d := &DriftDetector{
		comparators: make(map[string]DriftComparator),
		fallback:    DefaultComparator{},
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// Detect compares each desired resource against its observed counterpart and
// produces a DriftReport. Resources not in observed state are reported as
// missing. Resources with ObsUnknown are reported as unknown. Resources where
// the provider confirmed existence but attributes differ are reported as
// drifted. All others are clean.
func (d *DriftDetector) Detect(desired *model.DesiredState, observed *model.ObservedState) *DriftReport {
	report := &DriftReport{ClusterName: desired.ClusterName}
	obsMap := observed.ResourceMap()

	for i := range desired.Resources {
		dr := &desired.Resources[i]
		name := dr.ID.Key()

		obs := obsMap[name]
		if obs == nil {
			report.Missing = append(report.Missing, name)
			continue
		}

		switch obs.Status {
		case model.ObsNotFound:
			report.Missing = append(report.Missing, name)
		case model.ObsUnknown:
			report.Unknown = append(report.Unknown, name)
		case model.ObsFound:
			cmp := d.comparatorFor(dr.Provider)
			diffs := cmp.Compare(dr, obs)

			if len(diffs) > 0 {
				rd := ResourceDrift{
					ResourceName: name,
					Provider:     dr.Provider,
					Health:       string(obs.Health),
					Fields:       diffs,
				}
				report.Drifted = append(report.Drifted, rd)
			} else {
				report.Clean = append(report.Clean, name)
			}
		}
	}

	sort.Strings(report.Clean)
	sort.Strings(report.Missing)
	sort.Strings(report.Unknown)

	return report
}

func (d *DriftDetector) comparatorFor(provider string) DriftComparator {
	if c, ok := d.comparators[provider]; ok {
		return c
	}
	return d.fallback
}
