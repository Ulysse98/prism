package usefulwork

import "fmt"

// VerifyGHZCoherenceQuorumV1 requires every authorization
// to authenticate the exact same multibasis evidence,
// proof, policy and epoch.
//
// Existing settlement quorum rules remain authoritative
// for verifier eligibility and approval thresholds.
//
// Experimental: no API, persistence or finality guarantee.
func VerifyGHZCoherenceQuorumV1(
	proof Proof,
	evidence GHZCoherenceEvidenceV1,
	authorizations []GHZCoherenceAuthorizationV1,
	policy QuantumQuorumPolicy,
	epoch uint64,
) (QuantumQuorumResult, error) {
	rejected := QuantumQuorumResult{
		RequiredApprovals: policy.RequiredApprovals,
	}

	count := len(policy.AuthorizedVerifiers)

	if epoch == 0 || count == 0 || count > 64 ||
		policy.RequiredApprovals < 1 ||
		policy.RequiredApprovals > count {
		return rejected, fmt.Errorf(
			"invalid coherence quorum policy",
		)
	}

	if policy.Model != "ghz-ideal-v1" {
		return rejected, fmt.Errorf(
			"unsupported coherence quorum model",
		)
	}

	if len(authorizations) < policy.RequiredApprovals ||
		len(authorizations) > count {
		return rejected, fmt.Errorf(
			"invalid coherence authorization count",
		)
	}

	if err := VerifyGHZCoherenceEvidenceForProofV1(
		proof, evidence,
	); err != nil {
		return rejected, err
	}

	seen := make(map[string]struct{}, len(authorizations))

	reports := make(
		[]QuantumSettlementReport, 0,
		len(authorizations),
	)

	for i, auth := range authorizations {
		if err := VerifyGHZCoherenceAuthorizationV1(
			auth, proof, evidence, policy, epoch,
		); err != nil {
			return rejected, fmt.Errorf(
				"coherence authorization %d: %w",
				i, err,
			)
		}

		address := auth.Settlement.Bound.Report.VerifierAddress

		if _, duplicate := seen[address]; duplicate {
			return rejected, fmt.Errorf(
				"duplicate coherence verifier",
			)
		}

		seen[address] = struct{}{}

		reports = append(reports, auth.Settlement)
	}

	// Do not permit a coherence authorization to bypass
	// any existing settlement quorum rule.
	result, err := VerifyQuantumSettlementQuorum(
		proof, reports, policy, epoch,
	)

	if err != nil {
		return rejected, fmt.Errorf(
			"settlement quorum rejected: %w", err,
		)
	}

	if !result.Accepted ||
		result.Approvals < policy.RequiredApprovals {
		return rejected, fmt.Errorf(
			"coherence quorum not accepted",
		)
	}

	return result, nil
}
