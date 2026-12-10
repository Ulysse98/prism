package usefulwork

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/bits"

	"prism/internal/wallet"
)

const (
	GHZCoherenceAuthorizationVersionV1 = 1

	ghzAuthorizationDomainV1 = "Prism/GHZCoherenceAuthorization/v1\x00"
)

// GHZCoherenceAuthorizationV1 independently authenticates
// the complete multibasis evidence and its existing
// settlement authorization context.
//
// Experimental: not wired into the settlement API.
type GHZCoherenceAuthorizationV1 struct {
	Version        uint8                   `json:"version"`
	Settlement     QuantumSettlementReport `json:"settlement"`
	EvidenceDigest string                  `json:"evidence_digest"`
	Signature      string                  `json:"signature"`
}

// VerifyGHZCoherenceEvidenceForProofV1 checks structural
// integrity, ZZZ consistency and the experimental GHZ+
// coherence policy.
//
// These checks do not establish physical execution.
func VerifyGHZCoherenceEvidenceForProofV1(
	proof Proof,
	evidence GHZCoherenceEvidenceV1,
) error {
	if err := evidence.Validate(); err != nil {
		return err
	}

	if err := VerifyProof(proof); err != nil {
		return fmt.Errorf("invalid proof: %w", err)
	}

	qubits, shots, err :=
		QuantumSimulationParameters(proof.Task)

	if err != nil || qubits != 3 ||
		shots != GHZCoherenceShotsV1 {
		return fmt.Errorf("unsupported GHZ evidence task")
	}

	if len(proof.ResultValues) != 8 {
		return fmt.Errorf("invalid proof histogram size")
	}

	for i, count := range evidence.Counts[0] {
		if proof.ResultValues[i] != count {
			return fmt.Errorf("ZZZ evidence mismatch")
		}
	}

	if _, _, err := verifyIdealQuantumCounts(
		3, evidence.Counts[0][:], shots,
	); err != nil {
		return fmt.Errorf("invalid ZZZ evidence: %w", err)
	}

	// All expectations use the same denominator: shots.
	// Numerator = XXX - XYY - YXY - YYX.
	var numerator int64

	for basis := 1; basis < 5; basis++ {
		var parity int64

		for state, count := range evidence.Counts[basis] {
			if bits.OnesCount8(uint8(state))%2 == 0 {
				parity += int64(count)
			} else {
				parity -= int64(count)
			}
		}

		if basis == 1 {
			numerator += parity
		} else {
			numerator -= parity
		}
	}

	// Exact integer comparison: Mermin >= 3.9.
	// Values are bounded by Validate().
	if 10*numerator < 39*int64(shots) {
		return fmt.Errorf("GHZ coherence threshold rejected")
	}

	return nil
}

func ghzAuthorizationDigestV1(
	settlement QuantumSettlementReport,
	evidenceDigest [32]byte,
) ([32]byte, error) {
	contextDigest, err := quantumSettlementDigest(
		settlement.Bound,
	)
	if err != nil {
		return [32]byte{}, err
	}

	preimage := make(
		[]byte, 0,
		len(ghzAuthorizationDomainV1)+1+64,
	)

	preimage = append(
		preimage, ghzAuthorizationDomainV1...,
	)

	preimage = append(
		preimage, GHZCoherenceAuthorizationVersionV1,
	)

	preimage = append(preimage, contextDigest[:]...)
	preimage = append(preimage, evidenceDigest[:]...)

	return sha256.Sum256(preimage), nil
}

func SignGHZCoherenceAuthorizationV1(
	proof Proof,
	evidence GHZCoherenceEvidenceV1,
	verifier *wallet.Wallet,
	policy QuantumQuorumPolicy,
	epoch uint64,
) (GHZCoherenceAuthorizationV1, error) {
	var zero GHZCoherenceAuthorizationV1

	if err := VerifyGHZCoherenceEvidenceForProofV1(
		proof, evidence,
	); err != nil {
		return zero, err
	}

	settlement, err := SignQuantumSettlementReport(
		proof, verifier, policy, epoch,
	)
	if err != nil {
		return zero, err
	}

	if settlement.Bound.Report.Decision !=
		QuantumDecisionAccept {
		return zero, fmt.Errorf("settlement not accepted")
	}

	evidenceDigest, err := evidence.Digest()
	if err != nil {
		return zero, err
	}

	digest, err := ghzAuthorizationDigestV1(
		settlement, evidenceDigest,
	)
	if err != nil {
		return zero, err
	}

	return GHZCoherenceAuthorizationV1{
		Version:    GHZCoherenceAuthorizationVersionV1,
		Settlement: settlement,
		EvidenceDigest: hex.EncodeToString(
			evidenceDigest[:],
		),
		Signature: hex.EncodeToString(
			ed25519.Sign(verifier.PrivateKey, digest[:]),
		),
	}, nil
}

func VerifyGHZCoherenceAuthorizationV1(
	auth GHZCoherenceAuthorizationV1,
	proof Proof,
	evidence GHZCoherenceEvidenceV1,
	policy QuantumQuorumPolicy,
	epoch uint64,
) error {
	if auth.Version != GHZCoherenceAuthorizationVersionV1 {
		return fmt.Errorf("unsupported authorization version")
	}

	if err := VerifyGHZCoherenceEvidenceForProofV1(
		proof, evidence,
	); err != nil {
		return err
	}

	if err := VerifyQuantumSettlementReport(
		auth.Settlement, proof, policy, epoch,
	); err != nil {
		return fmt.Errorf("invalid settlement: %w", err)
	}

	if auth.Settlement.Bound.Report.Decision !=
		QuantumDecisionAccept {
		return fmt.Errorf("settlement not accepted")
	}

	evidenceDigest, err := evidence.Digest()
	if err != nil {
		return err
	}

	if auth.EvidenceDigest !=
		hex.EncodeToString(evidenceDigest[:]) {
		return fmt.Errorf("coherence evidence digest mismatch")
	}

	digest, err := ghzAuthorizationDigestV1(
		auth.Settlement, evidenceDigest,
	)
	if err != nil {
		return err
	}

	publicKey, err := wallet.DecodePublicKey(
		auth.Settlement.Bound.Report.VerifierPublicKey,
	)
	if err != nil {
		return err
	}

	signature, err := hex.DecodeString(auth.Signature)

	if err != nil || len(signature) != ed25519.SignatureSize {
		return fmt.Errorf("invalid coherence signature encoding")
	}

	if !ed25519.Verify(publicKey, digest[:], signature) {
		return fmt.Errorf("invalid coherence authorization")
	}

	return nil
}
