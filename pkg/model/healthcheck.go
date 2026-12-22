package model

import "github.com/KyloRilo/helios/pkg/model/compute"

func (hc Healthcheck) Probe() compute.HealthcheckProbe {
	return compute.HealthcheckProbe{
		Name: hc.Name,
		Test: hc.Test,
		HTTP: hc.HTTP,
		TCP:  hc.TCP,
		UDP:  hc.UDP,
		GRPC: hc.GRPC,
		Args: hc.Args,
	}
}

func (hc HealthcheckSpec) Probe() compute.HealthcheckProbe {
	return compute.HealthcheckProbe{
		Name: hc.Name,
		Test: hc.Test,
		HTTP: hc.HTTP,
		TCP:  hc.TCP,
		UDP:  hc.UDP,
		GRPC: hc.GRPC,
		Args: hc.Args,
	}
}

func (hc Healthcheck) ToCompute() compute.Healthcheck {
	return compute.Healthcheck{
		Name:                   hc.Name,
		Test:                   hc.Test,
		HTTP:                   hc.HTTP,
		Method:                 hc.Method,
		TCP:                    hc.TCP,
		UDP:                    hc.UDP,
		GRPC:                   hc.GRPC,
		Args:                   append([]string(nil), hc.Args...),
		Interval:               hc.Interval,
		Timeout:                hc.Timeout,
		Retries:                hc.Retries,
		StartPeriod:            hc.StartPeriod,
		TLSSkipVerify:          hc.TLSSkipVerify,
		GRPCUseTLS:             hc.GRPCUseTLS,
		SuccessBeforePassing:   hc.SuccessBeforePassing,
		FailuresBeforeCritical: hc.FailuresBeforeCritical,
		DeregisterAfter:        hc.DeregisterAfter,
	}
}

func (hc HealthcheckSpec) ToCompute() compute.Healthcheck {
	return compute.Healthcheck{
		Name:                   hc.Name,
		Test:                   hc.Test,
		HTTP:                   hc.HTTP,
		Method:                 hc.Method,
		TCP:                    hc.TCP,
		UDP:                    hc.UDP,
		GRPC:                   hc.GRPC,
		Args:                   append([]string(nil), hc.Args...),
		Interval:               hc.Interval,
		Timeout:                hc.Timeout,
		Retries:                hc.Retries,
		StartPeriod:            hc.StartPeriod,
		TLSSkipVerify:          hc.TLSSkipVerify,
		GRPCUseTLS:             hc.GRPCUseTLS,
		SuccessBeforePassing:   hc.SuccessBeforePassing,
		FailuresBeforeCritical: hc.FailuresBeforeCritical,
		DeregisterAfter:        hc.DeregisterAfter,
	}
}

func HealthchecksToCompute(healthchecks []Healthcheck) []compute.Healthcheck {
	result := make([]compute.Healthcheck, len(healthchecks))
	for i, hc := range healthchecks {
		result[i] = hc.ToCompute()
	}
	return result
}

func HealthcheckSpecsToCompute(healthchecks []HealthcheckSpec) []compute.Healthcheck {
	result := make([]compute.Healthcheck, len(healthchecks))
	for i, hc := range healthchecks {
		result[i] = hc.ToCompute()
	}
	return result
}

func HealthcheckSpecsFromCompute(healthchecks []compute.Healthcheck) []HealthcheckSpec {
	result := make([]HealthcheckSpec, len(healthchecks))
	for i, hc := range healthchecks {
		result[i] = HealthcheckSpec{
			Name:                   hc.Name,
			Interval:               hc.Interval,
			Timeout:                hc.Timeout,
			Test:                   hc.Test,
			HTTP:                   hc.HTTP,
			Method:                 hc.Method,
			TCP:                    hc.TCP,
			UDP:                    hc.UDP,
			GRPC:                   hc.GRPC,
			Args:                   append([]string(nil), hc.Args...),
			TLSSkipVerify:          hc.TLSSkipVerify,
			GRPCUseTLS:             hc.GRPCUseTLS,
			Retries:                hc.Retries,
			StartPeriod:            hc.StartPeriod,
			SuccessBeforePassing:   hc.SuccessBeforePassing,
			FailuresBeforeCritical: hc.FailuresBeforeCritical,
			DeregisterAfter:        hc.DeregisterAfter,
		}
	}
	return result
}

func healthcheckProbes(healthchecks []Healthcheck) []compute.HealthcheckProbe {
	probes := make([]compute.HealthcheckProbe, len(healthchecks))
	for i, hc := range healthchecks {
		probes[i] = hc.Probe()
	}
	return probes
}
