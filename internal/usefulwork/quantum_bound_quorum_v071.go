package usefulwork

import "fmt"

// VerifyQuantumPolicyBoundQuorum validates signed reports
// against an externally trusted policy and epoch.
//
// This primitive does not authorize settlement by itself.
// The caller must enforce the marketplace job context,
// trusted policy lifecycle and atomic settlement semantics.
func VerifyQuantumPolicyBoundQuorum(
	proof Proof,
	reports []QuantumPolicyBoundReport,
	policy QuantumQuorumPolicy,
	epoch uint64,
) (QuantumQuorumResult, error) {
	result := QuantumQuorumResult{
		RequiredApprovals: policy.RequiredApprovals,
	}

	if epoch == 0 {
		return result, fmt.Errorf("invalid quantum policy epoch")
	}

	count := len(policy.AuthorizedVerifiers)

	if count == 0 || count > 64 ||
		policy.RequiredApprovals < 1 ||
		policy.RequiredApprovals > count {
		return result, fmt.Errorf("invalid quantum quorum policy")
	}

	if len(reports) == 0 || len(reports) > count {
		return result, fmt.Errorf("invalid quantum report count")
	}

	if err := VerifyProof(proof); err != nil {
		return result, fmt.Errorf("invalid quantum proof: %w", err)
	}

	verified := make(
		[]QuantumVerificationReport,
		0,
		len(reports),
	)

	for i, bound := range reports {
		if err := VerifyQuantumPolicyBoundReport(
			bound, proof, policy, epoch,
		); err != nil {
			return result, fmt.Errorf(
				"invalid bound report %d: %w", i, err,
			)
		}

		verified = append(verified, bound.Report)
	}

	return VerifyQuantumQuorum(
		proof, verified, policy,
	)
}
