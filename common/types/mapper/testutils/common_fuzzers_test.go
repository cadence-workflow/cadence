package testutils

import (
	"testing"

	fuzz "github.com/google/gofuzz"
	"github.com/stretchr/testify/assert"

	"github.com/uber/cadence/common/types"
)

// fuzzerTestIterations is high enough that each branch of a small enum fuzzer
// is hit with overwhelming probability on every run.
const fuzzerTestIterations = 100

// fuzz.Continue cannot be constructed outside gofuzz, so the fuzzers are
// exercised the same way the mapper fuzz tests use them: registered via
// Funcs and invoked through Fuzz.
func TestEnumFuzzersGenerateOnlyValidValues(t *testing.T) {
	t.Run("ArchivalStatus", func(t *testing.T) {
		validValues := []types.ArchivalStatus{
			types.ArchivalStatusDisabled,
			types.ArchivalStatusEnabled,
		}
		f := fuzz.New().Funcs(ArchivalStatusFuzzer)
		for i := 0; i < fuzzerTestIterations; i++ {
			var v types.ArchivalStatus
			f.Fuzz(&v)
			assert.Contains(t, validValues, v)
		}
	})

	t.Run("FailureCategory", func(t *testing.T) {
		validValues := []types.FailureCategory{
			types.FailureCategoryStandard,
			types.FailureCategoryPoll,
			types.FailureCategoryFatal,
		}
		f := fuzz.New().Funcs(FailureCategoryFuzzer)
		for i := 0; i < fuzzerTestIterations; i++ {
			var v types.FailureCategory
			f.Fuzz(&v)
			assert.Contains(t, validValues, v)
		}
	})
}

func TestIsolationGroupConfigurationFuzzer(t *testing.T) {
	validStates := []types.IsolationGroupState{
		types.IsolationGroupStateInvalid,
		types.IsolationGroupStateHealthy,
		types.IsolationGroupStateDrained,
	}
	f := fuzz.New().Funcs(IsolationGroupConfigurationFuzzer)
	for i := 0; i < fuzzerTestIterations; i++ {
		var cfg types.IsolationGroupConfiguration
		f.Fuzz(&cfg)
		assert.LessOrEqual(t, len(cfg), 3)
		for key, partition := range cfg {
			// ToIsolationGroupConfig rebuilds the map key from GetName(), so a
			// fuzzed entry whose key and Name disagree would make round-trip
			// comparisons fail on the type's invariant rather than a mapper bug.
			assert.Equal(t, key, partition.Name)
			assert.Contains(t, validStates, partition.State)
		}
	}
}
