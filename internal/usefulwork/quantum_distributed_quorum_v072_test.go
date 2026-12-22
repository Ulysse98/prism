package usefulwork

import (
	"math/bits"
	"testing"

	"prism/internal/wallet"
)

// DQV-01 characterizes certificate safety under a fixed
// four-member policy. It is not a distributed consensus
// implementation or a durable signer lock.
func TestDQV01QuorumIntersection(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	_, worker, verifiers, policy := quantumQuorumFixture(t)

	fourth, err := wallet.New()
	if err != nil {
		t.Fatal(err)
	}

	verifiers = append(verifiers, fourth)

	policy.Model = "ghz-ideal-v1"
	policy.RequiredApprovals = 3
	policy.AuthorizedVerifiers = nil

	for _, verifier := range verifiers {
		policy.AuthorizedVerifiers = append(
			policy.AuthorizedVerifiers,
			verifier.Address,
		)
	}

	if len(verifiers) != 4 {
		t.Fatal("expected four independent identities")
	}

	const epoch uint64 = 7

	task, err := NewQuantumSimulationTask(3, 4096)
	if err != nil {
		t.Fatal(err)
	}

	proof, err := ExecuteCompute(
		task,
		"dqv01-job",
		"dqv01-chain",
		"dqv01-genesis",
		worker,
	)
	if err != nil {
		t.Fatal(err)
	}

	a := qpb03Evidence(t, idealMerminCountsV071())

	b := a

	// Change counts without changing parity.
	b.Counts[1][0] += 256
	b.Counts[1][3] -= 256

	digestA, err := a.Digest()
	if err != nil {
		t.Fatal(err)
	}

	digestB, err := b.Digest()
	if err != nil {
		t.Fatal(err)
	}

	if digestA == digestB {
		t.Fatal("expected distinct evidence commitments")
	}

	t.Logf("Evidence A: %x", digestA)
	t.Logf("Evidence B: %x", digestB)

	sign := func(
		e GHZCoherenceEvidenceV1,
	) []GHZCoherenceAuthorizationV1 {
		t.Helper()

		var auths []GHZCoherenceAuthorizationV1

		for _, verifier := range verifiers {
			auth, err := SignGHZCoherenceAuthorizationV1(
				proof, e, verifier, policy, epoch,
			)
			if err != nil {
				t.Fatal(err)
			}

			auths = append(auths, auth)
		}

		return auths
	}

	// All signatures exist only in this test fixture.
	// Vote masks below model which signatures are released.
	authA := sign(a)
	authB := sign(b)

	selectVotes := func(
		auths []GHZCoherenceAuthorizationV1,
		mask int,
	) []GHZCoherenceAuthorizationV1 {
		var selected []GHZCoherenceAuthorizationV1

		for i, auth := range auths {
			if mask&(1<<i) != 0 {
				selected = append(selected, auth)
			}
		}

		return selected
	}

	verify := func(
		e GHZCoherenceEvidenceV1,
		auths []GHZCoherenceAuthorizationV1,
		ep uint64,
	) bool {
		t.Helper()

		result, err := VerifyGHZCoherenceQuorumV1(
			proof, e, auths, policy, ep,
		)

		if err != nil {
			if result.Accepted || result.Approvals != 0 {
				t.Fatal("invalid rejection result")
			}
			return false
		}

		return result.Accepted
	}

	var validA, validB [16]bool

	t.Run("AllSignerSubsets", func(t *testing.T) {
		for mask := 0; mask < 16; mask++ {
			want := bits.OnesCount(uint(mask)) >= 3

			validA[mask] = verify(
				a, selectVotes(authA, mask), epoch,
			)

			validB[mask] = verify(
				b, selectVotes(authB, mask), epoch,
			)

			if validA[mask] != want ||
				validB[mask] != want {
				t.Fatalf("invalid subset %04b", mask)
			}
		}

		t.Log("PASS: 32 cryptographic subset checks")
	})

	t.Run("OneUnavailableVerifier", func(t *testing.T) {
		for absent := 0; absent < 4; absent++ {
			mask := 15 ^ (1 << absent)

			if !validA[mask] {
				t.Fatalf("unavailable verifier %d", absent)
			}
		}
	})

	t.Run("PartitionTwoAgainstTwo", func(t *testing.T) {
		for mask := 0; mask < 16; mask++ {
			if bits.OnesCount(uint(mask)) != 2 {
				continue
			}

			if validA[mask] || validB[15^mask] {
				t.Fatal("two-member partition certified")
			}
		}
	})

	t.Run("DuplicateSigner", func(t *testing.T) {
		duplicate := []GHZCoherenceAuthorizationV1{
			authA[0], authA[0], authA[1],
		}

		if verify(a, duplicate, epoch) {
			t.Fatal("duplicate signer accepted")
		}
	})

	t.Run("MixedEvidence", func(t *testing.T) {
		mixed := []GHZCoherenceAuthorizationV1{
			authA[0], authA[1], authB[2],
		}

		if verify(a, mixed, epoch) {
			t.Fatal("mixed evidence accepted")
		}
	})

	t.Run("WrongEpoch", func(t *testing.T) {
		if verify(a, authA[:3], epoch+1) {
			t.Fatal("stale epoch accepted")
		}
	})

	t.Run("ExhaustiveEquivocationModel", func(t *testing.T) {
		total := 0
		withinModel := 0
		conflicts := 0
		minimum := 4

		// Each verifier releases no vote, A, B,
		// or both: 4^4 = 256 configurations.
		for ma := 0; ma < 16; ma++ {
			for mb := 0; mb < 16; mb++ {
				total++

				equivocators :=
					bits.OnesCount(uint(ma & mb))

				if equivocators <= 1 {
					withinModel++
				}

				if !validA[ma] || !validB[mb] {
					continue
				}

				conflicts++

				if equivocators < minimum {
					minimum = equivocators
				}

				if equivocators <= 1 {
					t.Fatalf(
						"SECURITY FAILURE: A=%04b B=%04b",
						ma, mb,
					)
				}
			}
		}

		if total != 256 ||
			withinModel != 189 ||
			conflicts != 25 ||
			minimum != 2 {
			t.Fatalf(
				"total=%d safe-model=%d conflicts=%d min=%d",
				total, withinModel, conflicts, minimum,
			)
		}

		t.Logf(
			"EXHAUSTIVE PASS: configurations=%d within-model=%d",
			total, withinModel,
		)

		t.Logf(
			"FAULT BOUND PASS: minimum-equivocators=%d",
			minimum,
		)
	})

	t.Run("BeyondFaultBound", func(t *testing.T) {
		// A: V1,V2,V3
		// B: V2,V3,V4
		certA := selectVotes(authA, 0b0111)
		certB := selectVotes(authB, 0b1110)

		if !verify(a, certA, epoch) ||
			!verify(b, certB, epoch) {
			t.Fatal("expected valid conflicting certificates")
		}

		t.Log(
			"LIMIT CONFIRMED: two equivocators permit conflicting certificates",
		)
	})

	if !t.Failed() {
		t.Log("DQV01 QUORUM INTERSECTION PASS")
	}
}
