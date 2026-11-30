package usefulwork

import "testing"

func TestQuantumSettlementAuthorizationV071(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	proof, _, verifiers, policy := quantumQuorumFixture(t)

	const epoch uint64 = 7

	sign := func(i int) QuantumSettlementReport {
		t.Helper()

		report, err := SignQuantumSettlementReport(
			proof, verifiers[i], policy, epoch,
		)
		if err != nil {
			t.Fatal(err)
		}

		return report
	}

	a, b := sign(0), sign(1)

	t.Run("ValidQuorum", func(t *testing.T) {
		result, err := VerifyQuantumSettlementQuorum(
			proof,
			[]QuantumSettlementReport{a, b},
			policy, epoch,
		)

		if err != nil || !result.Accepted ||
			result.Approvals != 2 {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})

	tests := []struct {
		name    string
		reports []QuantumSettlementReport
		epoch   uint64
	}{
		{"MissingReports", nil, epoch},

		{"Insufficient",
			[]QuantumSettlementReport{a}, epoch},

		{"Duplicate",
			[]QuantumSettlementReport{a, a}, epoch},

		{"StaleEpoch",
			[]QuantumSettlementReport{a, b}, epoch + 1},

		{"MissingSettlementSignature",
			[]QuantumSettlementReport{
				a, {Bound: b.Bound},
			}, epoch},

		{"AuditSignatureReplay",
			[]QuantumSettlementReport{
				a, {
					Bound:     b.Bound,
					Signature: b.Bound.Signature,
				},
			}, epoch},

		{"SignatureSwap",
			[]QuantumSettlementReport{
				a, {
					Bound:     b.Bound,
					Signature: a.Signature,
				},
			}, epoch},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := VerifyQuantumSettlementQuorum(
				proof, tc.reports, policy, tc.epoch,
			)

			if err == nil || result.Accepted {
				t.Fatal("invalid settlement authorization accepted")
			}

			t.Logf("REJECT: %v", err)
		})
	}
}
