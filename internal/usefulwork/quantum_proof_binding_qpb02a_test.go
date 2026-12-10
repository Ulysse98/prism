package usefulwork

import (
	"fmt"
	"reflect"
	"testing"
)

func TestQPB02ASameScoreSubstitution(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	original := idealMerminCountsV071()
	substitute := idealMerminCountsV071()

	// Redistribute measurements within the same parity class.
	substitute["XXX"]["000"] += 256
	substitute["XXX"]["011"] -= 256

	if reflect.DeepEqual(original, substitute) {
		t.Fatal("fixtures must differ")
	}

	if !reflect.DeepEqual(
		original["ZZZ"], substitute["ZZZ"],
	) {
		t.Fatal("ZZZ must remain unchanged")
	}

	a, err := verifyGHZMerminV071(original)
	if err != nil {
		t.Fatal(err)
	}

	b, err := verifyGHZMerminV071(substitute)
	if err != nil {
		t.Fatal(err)
	}

	if a.Mermin != 4 || b.Mermin != 4 ||
		a.Fidelity != 1 || b.Fidelity != 1 {
		t.Fatalf("unexpected metrics: A=%+v B=%+v", a, b)
	}

	t.Logf("A: M=%.6f F=%.6f", a.Mermin, a.Fidelity)
	t.Logf("B: M=%.6f F=%.6f", b.Mermin, b.Fidelity)
	t.Log("CONFIRMED: different histograms, identical metrics")

	_, worker, verifiers, policy := quantumQuorumFixture(t)

	policy.Model = "ghz-ideal-v1"

	task, err := NewQuantumSimulationTask(3, 4096)
	if err != nil {
		t.Fatal(err)
	}

	proof, err := ExecuteCompute(
		task,
		"qpb02a-job",
		"qpb02a-chain",
		"qpb02a-genesis",
		worker,
	)
	if err != nil {
		t.Fatal(err)
	}

	const epoch uint64 = 7

	reports := make([]QuantumSettlementReport, 2)

	for i := range reports {
		reports[i], err = SignQuantumSettlementReport(
			proof, verifiers[i], policy, epoch,
		)
		if err != nil {
			t.Fatal(err)
		}
	}

	fixtures := []struct {
		name   string
		counts merminCountsV071
	}{
		{"Original", original},
		{"SameScoreSubstitute", substitute},
	}

	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			z := make([]uint64, 8)

			for i := range z {
				z[i] = fixture.counts["ZZZ"][fmt.Sprintf("%03b", i)]
			}

			if !reflect.DeepEqual(z, proof.ResultValues) {
				t.Fatal("fixture does not match proof ZZZ")
			}

			if _, err := verifyGHZMerminV071(
				fixture.counts,
			); err != nil {
				t.Fatal(err)
			}

			// Legacy quorum receives no multibasis evidence.
			result, err := VerifyQuantumSettlementQuorum(
				proof, reports, policy, epoch,
			)

			if err != nil || !result.Accepted {
				t.Fatalf("result=%+v err=%v", result, err)
			}

			t.Log("legacy quorum accepted unchanged proof")
		})
	}

	t.Log("CONFIRMED: multibasis evidence outside legacy quorum")
}

func TestQPB02AExistingJobBinding(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	proof, worker, verifiers, policy := quantumQuorumFixture(t)

	const epoch uint64 = 7

	reports := make([]QuantumSettlementReport, 2)

	for i := range reports {
		report, err := SignQuantumSettlementReport(
			proof, verifiers[i], policy, epoch,
		)
		if err != nil {
			t.Fatal(err)
		}
		reports[i] = report
	}

	result, err := VerifyQuantumSettlementQuorum(
		proof, reports, policy, epoch,
	)
	if err != nil || !result.Accepted {
		t.Fatalf("baseline result=%+v err=%v", result, err)
	}

	alternate, err := ExecuteCompute(
		proof.Task,
		proof.JobID+"-alternate",
		proof.ChainID,
		proof.GenesisHash,
		worker,
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := VerifyProof(alternate); err != nil {
		t.Fatal(err)
	}

	if alternate.ID == proof.ID {
		t.Fatal("alternate proof ID must differ")
	}

	result, err = VerifyQuantumSettlementQuorum(
		alternate, reports, policy, epoch,
	)

	if err == nil || result.Accepted {
		t.Fatal("cross-job authorization accepted")
	}

	t.Logf("CONFIRMED: existing job binding rejects: %v", err)
}
