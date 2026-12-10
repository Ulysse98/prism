package usefulwork

import (
	"encoding/hex"
	"testing"
)

func TestQPB04BCoherenceQuorum(t *testing.T) {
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
		"qpb04b-job",
		"qpb04b-chain",
		"qpb04b-genesis",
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

	a := sign(original, 0)
	b := sign(original, 1)
	c := sign(original, 2)

	altA := sign(substitute, 0)
	altB := sign(substitute, 1)

	// Confirm that the alternative authorization is valid
	// individually before testing mixed-evidence rejection.
	if err := VerifyGHZCoherenceAuthorizationV1(
		altB, proof, substitute, policy, epoch,
	); err != nil {
		t.Fatal(err)
	}

	accept := func(
		t *testing.T,
		e GHZCoherenceEvidenceV1,
		auths []GHZCoherenceAuthorizationV1,
		want int,
	) {
		t.Helper()

		result, err := VerifyGHZCoherenceQuorumV1(
			proof, e, auths, policy, epoch,
		)

		if err != nil || !result.Accepted ||
			result.Approvals != want {
			t.Fatalf("result=%+v err=%v", result, err)
		}

		t.Logf(
			"ACCEPT: approvals=%d required=%d",
			result.Approvals, result.RequiredApprovals,
		)
	}

	reject := func(
		t *testing.T,
		e GHZCoherenceEvidenceV1,
		auths []GHZCoherenceAuthorizationV1,
		p QuantumQuorumPolicy,
		ep uint64,
	) {
		t.Helper()

		result, err := VerifyGHZCoherenceQuorumV1(
			proof, e, auths, p, ep,
		)

		if err == nil || result.Accepted ||
			result.Approvals != 0 {
			t.Fatalf("result=%+v err=%v", result, err)
		}

		t.Logf("REJECT: %v", err)
	}

	t.Run("ValidTwoOfThree", func(t *testing.T) {
		accept(t, original,
			[]GHZCoherenceAuthorizationV1{a, b}, 2)
	})

	t.Run("ValidThreeOfThree", func(t *testing.T) {
		accept(t, original,
			[]GHZCoherenceAuthorizationV1{a, b, c}, 3)
	})

	t.Run("OrderIndependent", func(t *testing.T) {
		accept(t, original,
			[]GHZCoherenceAuthorizationV1{b, a}, 2)
	})

	t.Run("ValidAlternativeQuorum", func(t *testing.T) {
		accept(t, substitute,
			[]GHZCoherenceAuthorizationV1{
				altA, altB,
			}, 2)
	})

	t.Run("Empty", func(t *testing.T) {
		reject(t, original, nil, policy, epoch)
	})

	t.Run("Insufficient", func(t *testing.T) {
		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a},
			policy, epoch)
	})

	t.Run("DuplicateVerifier", func(t *testing.T) {
		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, a},
			policy, epoch)
	})

	t.Run("DuplicateSurplus", func(t *testing.T) {
		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b, a},
			policy, epoch)
	})

	t.Run("TooMany", func(t *testing.T) {
		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b, c, a},
			policy, epoch)
	})

	t.Run("MixedValidDigests", func(t *testing.T) {
		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, altB},
			policy, epoch)
	})

	t.Run("SubstitutedEvidence", func(t *testing.T) {
		reject(t, substitute,
			[]GHZCoherenceAuthorizationV1{a, b},
			policy, epoch)
	})

	t.Run("RecomputedDigests", func(t *testing.T) {
		forgedA, forgedB := a, b

		digest := qpb03Digest(t, substitute)
		d := hex.EncodeToString(digest[:])

		forgedA.EvidenceDigest = d
		forgedB.EvidenceDigest = d

		reject(t, substitute,
			[]GHZCoherenceAuthorizationV1{
				forgedA, forgedB,
			}, policy, epoch)
	})

	t.Run("InvalidSurplusSignature", func(t *testing.T) {
		bad := c
		bad.Signature = ""

		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b, bad},
			policy, epoch)
	})

	t.Run("LegacyOnly", func(t *testing.T) {
		bad := b
		bad.Signature = b.Settlement.Signature

		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, bad},
			policy, epoch)
	})

	t.Run("WrongEpoch", func(t *testing.T) {
		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b},
			policy, epoch+1)
	})

	t.Run("ZeroEpoch", func(t *testing.T) {
		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b},
			policy, 0)
	})

	t.Run("PolicyThresholdChanged", func(t *testing.T) {
		bad := policy
		bad.RequiredApprovals = 1

		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b},
			bad, epoch)
	})

	t.Run("UnauthorizedVerifier", func(t *testing.T) {
		bad := policy

		bad.AuthorizedVerifiers = []string{
			verifiers[1].Address,
			verifiers[2].Address,
		}

		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b},
			bad, epoch)
	})

	t.Run("WrongModel", func(t *testing.T) {
		bad := policy
		bad.Model = "bell-ideal-v1"

		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b},
			bad, epoch)
	})

	t.Run("ImpossibleThreshold", func(t *testing.T) {
		bad := policy
		bad.RequiredApprovals = 4

		reject(t, original,
			[]GHZCoherenceAuthorizationV1{a, b, c},
			bad, epoch)
	})

	t.Run("MalformedEvidence", func(t *testing.T) {
		bad := original
		bad.Counts[4][1] = ^uint64(0)

		reject(t, bad,
			[]GHZCoherenceAuthorizationV1{a, b},
			policy, epoch)
	})

	t.Run("CrossJobQuorumReplay", func(t *testing.T) {
		alternate, err := ExecuteCompute(
			task,
			"qpb04b-alternate-job",
			proof.ChainID,
			proof.GenesisHash,
			worker,
		)
		if err != nil {
			t.Fatal(err)
		}

		result, err := VerifyGHZCoherenceQuorumV1(
			alternate, original,
			[]GHZCoherenceAuthorizationV1{a, b},
			policy, epoch,
		)

		if err == nil || result.Accepted ||
			result.Approvals != 0 {
			t.Fatalf("result=%+v err=%v", result, err)
		}

		t.Logf("REJECT: %v", err)
	})
}
