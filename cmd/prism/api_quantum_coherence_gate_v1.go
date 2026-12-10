package main

import (
	"fmt"

	"prism/internal/usefulwork"
)

// quantumCoherenceBundleV1 carries the evidence and
// signatures required by the experimental coherence mode.
type quantumCoherenceBundleV1 struct {
	Evidence       usefulwork.GHZCoherenceEvidenceV1
	Authorizations []usefulwork.GHZCoherenceAuthorizationV1
}

// verifyQuantumCoherenceSettlementGateV1 is a validation
// primitive for future fresh settlement integration.
//
// requireCoherence MUST originate from trusted server
// configuration, never from an HTTP request.
//
// This function does not authorize payment by itself.
// The caller must additionally validate job and chain
// context, active policy history, durable authorization
// and settlement state under the appropriate locks.
//
// Historical recovery is outside this function's scope.
func (api *apiServer) verifyQuantumCoherenceSettlementGateV1(
	task usefulwork.Task,
	proof usefulwork.Proof,
	reports []usefulwork.QuantumSettlementReport,
	bundle *quantumCoherenceBundleV1,
	requireCoherence bool,
) error {
	if api == nil {
		return fmt.Errorf("missing API server")
	}

	if task.ID != proof.Task.ID ||
		task.Type != proof.Task.Type {
		return fmt.Errorf("settlement task mismatch")
	}

	if !requireCoherence {
		if bundle != nil {
			return fmt.Errorf(
				"coherence settlement is not configured",
			)
		}

		return api.verifyQuantumSettlementGate(
			task, proof, reports,
		)
	}

	config := api.quantumStrictSettlement

	if config == nil {
		return fmt.Errorf(
			"coherence requires strict settlement",
		)
	}

	if config.Epoch == 0 ||
		config.Policy.Model != "ghz-ideal-v1" {
		return fmt.Errorf(
			"invalid coherence settlement configuration",
		)
	}

	if task.Type != usefulwork.TaskTypeQuantumSimulation {
		if bundle != nil || len(reports) != 0 {
			return fmt.Errorf(
				"quantum authorization on non-quantum job",
			)
		}

		return api.verifyQuantumSettlementGate(
			task, proof, reports,
		)
	}

	if len(reports) != 0 {
		return fmt.Errorf(
			"legacy reports forbidden in coherence mode",
		)
	}

	if bundle == nil {
		return fmt.Errorf(
			"coherence authorization required",
		)
	}

	qubits, shots, err :=
		usefulwork.QuantumSimulationParameters(task)

	if err != nil || qubits != 3 ||
		shots != usefulwork.GHZCoherenceShotsV1 {
		return fmt.Errorf("unsupported coherence task")
	}

	result, err := usefulwork.VerifyGHZCoherenceQuorumV1(
		proof,
		bundle.Evidence,
		bundle.Authorizations,
		config.Policy,
		config.Epoch,
	)

	if err != nil {
		return fmt.Errorf(
			"coherence settlement rejected: %w", err,
		)
	}

	if !result.Accepted {
		return fmt.Errorf(
			"coherence settlement quorum not accepted",
		)
	}

	return nil
}
