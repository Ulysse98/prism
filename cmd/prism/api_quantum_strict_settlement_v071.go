package main

import (
	"fmt"

	"prism/internal/usefulwork"
)

// Experimental server-owned configuration.
// Must remain immutable after server initialization.
// A nil configuration preserves historical settlement.
type quantumStrictSettlementConfig struct {
	// Experimental server-owned mode. Never supplied by clients.
	RequireCoherence bool
	Policy           usefulwork.QuantumQuorumPolicy
	Epoch            uint64
}

// Caller must hold stateMu and validate the job and proof
// context before invoking this gate.
func (api *apiServer) verifyQuantumSettlementGate(
	task usefulwork.Task,
	proof usefulwork.Proof,
	reports []usefulwork.QuantumSettlementReport,
) error {
	if task.Type != usefulwork.TaskTypeQuantumSimulation {
		if len(reports) != 0 {
			return fmt.Errorf(
				"quantum reports on non-quantum job",
			)
		}
		return nil
	}

	config := api.quantumStrictSettlement

	if config == nil {
		if len(reports) != 0 {
			return fmt.Errorf(
				"strict quantum settlement is not configured",
			)
		}
		return nil
	}

	result, err := usefulwork.VerifyQuantumSettlementQuorum(
		proof,
		reports,
		config.Policy,
		config.Epoch,
	)
	if err != nil {
		return fmt.Errorf(
			"strict quantum settlement rejected: %w", err,
		)
	}

	if !result.Accepted {
		return fmt.Errorf(
			"strict quantum settlement quorum not accepted",
		)
	}

	return nil
}
