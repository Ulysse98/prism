package usefulwork

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"prism/internal/wallet"
)

const quantumSettlementDomain = "Prism/QuantumSettlementAuthorization/v1\x00"

type QuantumSettlementReport struct {
	Bound     QuantumPolicyBoundReport `json:"bound"`
	Signature string                   `json:"signature"`
}

func quantumSettlementDigest(
	bound QuantumPolicyBoundReport,
) ([32]byte, error) {
	digest, err := quantumPolicyBoundDigest(bound)
	if err != nil {
		return [32]byte{}, err
	}

	preimage := append(
		[]byte(quantumSettlementDomain),
		digest[:]...,
	)

	return sha256.Sum256(preimage), nil
}

func SignQuantumSettlementReport(
	proof Proof,
	verifier *wallet.Wallet,
	policy QuantumQuorumPolicy,
	epoch uint64,
) (QuantumSettlementReport, error) {
	bound, err := SignQuantumPolicyBoundReport(
		proof, verifier, policy, epoch,
	)
	if err != nil {
		return QuantumSettlementReport{}, err
	}

	digest, err := quantumSettlementDigest(bound)
	if err != nil {
		return QuantumSettlementReport{}, err
	}

	return QuantumSettlementReport{
		Bound: bound,
		Signature: hex.EncodeToString(
			ed25519.Sign(verifier.PrivateKey, digest[:]),
		),
	}, nil
}

func VerifyQuantumSettlementReport(
	report QuantumSettlementReport,
	proof Proof,
	policy QuantumQuorumPolicy,
	epoch uint64,
) error {
	if err := VerifyQuantumPolicyBoundReport(
		report.Bound, proof, policy, epoch,
	); err != nil {
		return err
	}

	publicKey, err := wallet.DecodePublicKey(
		report.Bound.Report.VerifierPublicKey,
	)
	if err != nil {
		return err
	}

	signature, err := hex.DecodeString(report.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return fmt.Errorf("invalid settlement signature")
	}

	digest, err := quantumSettlementDigest(report.Bound)
	if err != nil {
		return err
	}

	if !ed25519.Verify(publicKey, digest[:], signature) {
		return fmt.Errorf("invalid settlement authorization")
	}

	return nil
}

func VerifyQuantumSettlementQuorum(
	proof Proof,
	reports []QuantumSettlementReport,
	policy QuantumQuorumPolicy,
	epoch uint64,
) (QuantumQuorumResult, error) {
	result := QuantumQuorumResult{
		RequiredApprovals: policy.RequiredApprovals,
	}

	count := len(policy.AuthorizedVerifiers)

	if epoch == 0 || count == 0 || count > 64 ||
		policy.RequiredApprovals < 1 ||
		policy.RequiredApprovals > count {
		return result, fmt.Errorf("invalid settlement policy")
	}

	if len(reports) == 0 || len(reports) > count {
		return result, fmt.Errorf("invalid settlement report count")
	}

	bound := make(
		[]QuantumPolicyBoundReport, 0, len(reports),
	)

	for i, report := range reports {
		if err := VerifyQuantumSettlementReport(
			report, proof, policy, epoch,
		); err != nil {
			return result, fmt.Errorf(
				"settlement report %d: %w", i, err,
			)
		}

		bound = append(bound, report.Bound)
	}

	return VerifyQuantumPolicyBoundQuorum(
		proof, bound, policy, epoch,
	)
}
