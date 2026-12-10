package usefulwork

import (
	"crypto/ed25519"
	"encoding/hex"
	"testing"
)

func TestQPB04ASignedAuthorization(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	_, worker, verifiers, policy := quantumQuorumFixture(t)

	policy.Model = "ghz-ideal-v1"

	const epoch uint64 = 7

	task, err := NewQuantumSimulationTask(3, 4096)
	if err != nil {
		t.Fatal(err)
	}

	proof, err := ExecuteCompute(
		task,
		"qpb04a-job",
		"qpb04a-chain",
		"qpb04a-genesis",
		worker,
	)
	if err != nil {
		t.Fatal(err)
	}

	original := qpb03Evidence(
		t, idealMerminCountsV071(),
	)

	substitute := original

	substitute.Counts[1][0] += 256
	substitute.Counts[1][3] -= 256

	sign := func(
		e GHZCoherenceEvidenceV1,
		i int,
	) GHZCoherenceAuthorizationV1 {
		t.Helper()

		auth, err := SignGHZCoherenceAuthorizationV1(
			proof, e, verifiers[i], policy, epoch,
		)
		if err != nil {
			t.Fatal(err)
		}

		return auth
	}

	verify := func(
		auth GHZCoherenceAuthorizationV1,
		p Proof,
		e GHZCoherenceEvidenceV1,
	) error {
		return VerifyGHZCoherenceAuthorizationV1(
			auth, p, e, policy, epoch,
		)
	}

	reject := func(t *testing.T, err error) {
		t.Helper()

		if err == nil {
			t.Fatal("invalid authorization accepted")
		}

		t.Logf("REJECT: %v", err)
	}

	a := sign(original, 0)
	b := sign(substitute, 0)
	c := sign(original, 1)

	t.Run("ValidOriginal", func(t *testing.T) {
		if err := verify(a, proof, original); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("ValidIndependentlySignedSubstitute", func(t *testing.T) {
		if err := verify(b, proof, substitute); err != nil {
			t.Fatal(err)
		}

		if a.EvidenceDigest == b.EvidenceDigest ||
			a.Signature == b.Signature {
			t.Fatal("distinct evidence not distinguished")
		}
	})

	t.Run("SameScoreSubstitution", func(t *testing.T) {
		reject(t, verify(a, proof, substitute))
	})

	t.Run("RecomputedDigestWithoutSignature", func(t *testing.T) {
		forged := a
		digest := qpb03Digest(t, substitute)

		forged.EvidenceDigest = hex.EncodeToString(
			digest[:],
		)

		reject(t, verify(forged, proof, substitute))
	})

	t.Run("EveryBasisBound", func(t *testing.T) {
		for i, name := range merminBasesV071 {
			t.Run(name, func(t *testing.T) {
				changed := original

				from, to := 0, 7

				if i == 1 {
					from, to = 0, 3
				} else if i > 1 {
					from, to = 1, 2
				}

				changed.Counts[i][from]--
				changed.Counts[i][to]++

				reject(t, verify(a, proof, changed))
			})
		}
	})

	t.Run("WrongVersion", func(t *testing.T) {
		forged := a
		forged.Version++

		reject(t, verify(forged, proof, original))
	})

	t.Run("MissingSignature", func(t *testing.T) {
		forged := a
		forged.Signature = ""

		reject(t, verify(forged, proof, original))
	})

	t.Run("LegacySignatureReplay", func(t *testing.T) {
		forged := a
		forged.Signature = a.Settlement.Signature

		reject(t, verify(forged, proof, original))
	})

	t.Run("AuditSignatureReplay", func(t *testing.T) {
		forged := a
		forged.Signature = a.Settlement.Bound.Signature

		reject(t, verify(forged, proof, original))
	})

	t.Run("VerifierSignatureSwap", func(t *testing.T) {
		forged := a
		forged.Signature = c.Signature

		reject(t, verify(forged, proof, original))
	})

	t.Run("SettlementContextSwap", func(t *testing.T) {
		forged := a
		forged.Settlement = c.Settlement

		reject(t, verify(forged, proof, original))
	})

	t.Run("CrossJobReplay", func(t *testing.T) {
		alternate, err := ExecuteCompute(
			task,
			"qpb04a-other-job",
			proof.ChainID,
			proof.GenesisHash,
			worker,
		)
		if err != nil {
			t.Fatal(err)
		}

		reject(t, verify(a, alternate, original))

		// Supply a fresh, valid legacy settlement.
		// The original coherence signature must still fail.
		fresh, err := SignQuantumSettlementReport(
			alternate, verifiers[0], policy, epoch,
		)
		if err != nil {
			t.Fatal(err)
		}

		forged := a
		forged.Settlement = fresh

		reject(t, verify(forged, alternate, original))
	})

	t.Run("CrossProofReplay", func(t *testing.T) {
		alternate := proof

		alternate.ResultValues = append(
			[]uint64(nil), proof.ResultValues...,
		)

		alternate.ResultValues[0]--
		alternate.ResultValues[7]++

		alternate.OutputHash, err =
			calculateValuesOutputHash(
				alternate.ResultValues,
			)
		if err != nil {
			t.Fatal(err)
		}

		alternate.ID = CalculateComputeProofID(alternate)

		alternate.Signature = hex.EncodeToString(
			ed25519.Sign(
				worker.PrivateKey,
				[]byte(alternate.ID),
			),
		)

		if err := VerifyProof(alternate); err != nil {
			t.Fatal(err)
		}

		changed := original

		changed.Counts[0][0]--
		changed.Counts[0][7]++

		fresh, err := SignQuantumSettlementReport(
			alternate, verifiers[0], policy, epoch,
		)
		if err != nil {
			t.Fatal(err)
		}

		forged := a
		forged.Settlement = fresh

		digest := qpb03Digest(t, changed)
		forged.EvidenceDigest = hex.EncodeToString(
			digest[:],
		)

		reject(t, verify(forged, alternate, changed))
	})

	t.Run("WrongEpoch", func(t *testing.T) {
		reject(t, VerifyGHZCoherenceAuthorizationV1(
			a, proof, original, policy, epoch+1,
		))
	})

	t.Run("WrongPolicy", func(t *testing.T) {
		changed := policy
		changed.RequiredApprovals = 1

		reject(t, VerifyGHZCoherenceAuthorizationV1(
			a, proof, original, changed, epoch,
		))
	})

	t.Run("UnauthorizedSigner", func(t *testing.T) {
		restricted := policy

		restricted.AuthorizedVerifiers = []string{
			verifiers[1].Address,
			verifiers[2].Address,
		}

		_, err := SignGHZCoherenceAuthorizationV1(
			proof, original, verifiers[0],
			restricted, epoch,
		)

		reject(t, err)
	})

	t.Run("WorkerSelfVerification", func(t *testing.T) {
		_, err := SignGHZCoherenceAuthorizationV1(
			proof, original, worker, policy, epoch,
		)

		reject(t, err)
	})

	t.Run("ZZZMismatch", func(t *testing.T) {
		changed := original

		changed.Counts[0][0]--
		changed.Counts[0][7]++

		_, err := SignGHZCoherenceAuthorizationV1(
			proof, changed, verifiers[0],
			policy, epoch,
		)

		reject(t, err)
	})

	t.Run("WrongGHZPhase", func(t *testing.T) {
		changed := original
		changed.Counts[1] = original.Counts[2]

		_, err := SignGHZCoherenceAuthorizationV1(
			proof, changed, verifiers[0],
			policy, epoch,
		)

		reject(t, err)
	})

	t.Run("InvalidCounter", func(t *testing.T) {
		changed := original
		changed.Counts[1][0] = ^uint64(0)

		_, err := SignGHZCoherenceAuthorizationV1(
			proof, changed, verifiers[0],
			policy, epoch,
		)

		reject(t, err)
	})

	t.Run("MerminThresholdBoundary", func(t *testing.T) {
		pass := original

		// M = 4 - 2*204/4096 = 3.900390625.
		pass.Counts[1][0] -= 204
		pass.Counts[1][1] += 204

		if err := VerifyGHZCoherenceEvidenceForProofV1(
			proof, pass,
		); err != nil {
			t.Fatal(err)
		}

		fail := original

		// M = 4 - 2*205/4096 = 3.89990234375.
		fail.Counts[1][0] -= 205
		fail.Counts[1][1] += 205

		reject(t, VerifyGHZCoherenceEvidenceForProofV1(
			proof, fail,
		))
	})
}
