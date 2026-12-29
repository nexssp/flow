package builder

import (
	"strings"
	"time"

	flowrequire "github.com/nexssp/flow/extensions/require"
	flowresilience "github.com/nexssp/flow/extensions/resilience"
)

type generatedResilienceSettings struct {
	retryDefaultMax         int
	retryBackoff            string
	retryMinBackoff         time.Duration
	retryMaxBackoff         time.Duration
	retryAll                bool
	breakerFailureThreshold int
	breakerResetTimeout     time.Duration
}

func generatedResilienceSettingsFromMeta(meta map[string]any) (generatedResilienceSettings, error) {
	cfg, err := flowresilience.ConfigFromOptions(generatedResilienceOptions(meta))
	if err != nil {
		return generatedResilienceSettings{}, err
	}
	return generatedResilienceSettings{
		retryDefaultMax:         cfg.Retry.DefaultMax,
		retryBackoff:            cfg.Retry.Backoff,
		retryMinBackoff:         cfg.Retry.MinBackoff,
		retryMaxBackoff:         cfg.Retry.MaxBackoff,
		retryAll:                cfg.Retry.RetryAll,
		breakerFailureThreshold: cfg.CircuitBreaker.FailureThreshold,
		breakerResetTimeout:     cfg.CircuitBreaker.ResetTimeout,
	}, nil
}

func generatedResilienceOptions(meta map[string]any) map[string]string {
	requirements, _ := meta["require"].([]flowrequire.Requirement)
	for _, id := range []string{resilienceExtensionName, retryExtensionName} {
		for i := range requirements {
			requirement := &requirements[i]
			if requirement.Import == id || strings.HasSuffix(requirement.PackagePath, "/extensions/"+id) {
				return requirement.Options
			}
		}
	}
	return nil
}
