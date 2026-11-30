package usefulwork

import "testing"

func TestQuantumBoundQuorumV071(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	for _, model := range []string{
		"bell-ideal-v1",
		"ghz-ideal-v1",
	} {
		t.Run(model, func(t *testing.T) {
			proof, worker, verifiers, policy :=
				quantumQuorumFixture(t)

			if model == "ghz-ideal-v1" {
				task, err := NewQuantumSimulationTask(3, 4096)
				if err != nil {
					t.Fatal(err)
				}

				proof, err = ExecuteCompute(
					task, "ghz-job", "ghz-chain",
					"ghz-genesis", worker,
				)
				if err != nil {
					t.Fatal(err)
				}
			}

			policy.Model = model

			const epoch uint64 = 7

			sign := func(i int) QuantumPolicyBoundReport {
				t.Helper()

				report, err := SignQuantumPolicyBoundReport(
					proof, verifiers[i], policy, epoch,
				)
				if err != nil {
					t.Fatal(err)
				}
				return report
			}

			a, b, c := sign(0), sign(1), sign(2)

			reject := func(
				t *testing.T,
				reports []QuantumPolicyBoundReport,
				p QuantumQuorumPolicy,
				e uint64,
			) {
				t.Helper()

				result, err := VerifyQuantumPolicyBoundQuorum(
					proof, reports, p, e,
				)

				if err == nil || result.Accepted {
					t.Fatal("invalid quorum accepted")
				}

				t.Logf("REJECT: %v", err)
			}

			t.Run("ValidTwoOfThree", func(t *testing.T) {
				result, err := VerifyQuantumPolicyBoundQuorum(
					proof,
					[]QuantumPolicyBoundReport{a, b},
					policy, epoch,
				)

				if err != nil ||
					!result.Accepted ||
					result.Approvals != 2 ||
					result.ReportsChecked != 2 {
					t.Fatalf("result=%+v err=%v", result, err)
				}
			})

			t.Run("ValidThreeOfThree", func(t *testing.T) {
				result, err := VerifyQuantumPolicyBoundQuorum(
					proof,
					[]QuantumPolicyBoundReport{a, b, c},
					policy, epoch,
				)

				if err != nil ||
					!result.Accepted ||
					result.Approvals != 3 {
					t.Fatalf("result=%+v err=%v", result, err)
				}
			})

			t.Run("MissingReports", func(t *testing.T) {
				reject(t, nil, policy, epoch)
			})

			t.Run("Insufficient", func(t *testing.T) {
				reject(t, []QuantumPolicyBoundReport{a},
					policy, epoch)
			})

			t.Run("Duplicate", func(t *testing.T) {
				reject(t, []QuantumPolicyBoundReport{a, a},
					policy, epoch)
			})

			t.Run("StaleEpoch", func(t *testing.T) {
				reject(t, []QuantumPolicyBoundReport{a, b},
					policy, epoch+1)
			})

			t.Run("ZeroEpoch", func(t *testing.T) {
				reject(t, []QuantumPolicyBoundReport{a, b},
					policy, 0)
			})

			t.Run("TamperedSignature", func(t *testing.T) {
				bad := b
				bad.Signature = "00"

				reject(t, []QuantumPolicyBoundReport{a, bad},
					policy, epoch)
			})

			t.Run("TamperedFingerprint", func(t *testing.T) {
				bad := b
				bad.PolicyFingerprint = "invalid"

				reject(t, []QuantumPolicyBoundReport{a, bad},
					policy, epoch)
			})

			t.Run("ChangedThreshold", func(t *testing.T) {
				changed := policy
				changed.RequiredApprovals = 1

				reject(t, []QuantumPolicyBoundReport{a, b},
					changed, epoch)
			})

			t.Run("ChangedRoster", func(t *testing.T) {
				changed := policy
				changed.AuthorizedVerifiers = []string{
					verifiers[0].Address,
					verifiers[2].Address,
				}

				reject(t, []QuantumPolicyBoundReport{a, b},
					changed, epoch)
			})

			t.Run("CrossJobReplay", func(t *testing.T) {
				other, err := ExecuteCompute(
					proof.Task, "other-job",
					"other-chain", "other-genesis",
					worker,
				)
				if err != nil {
					t.Fatal(err)
				}

				result, err := VerifyQuantumPolicyBoundQuorum(
					other,
					[]QuantumPolicyBoundReport{a, b},
					policy, epoch,
				)

				if err == nil || result.Accepted {
					t.Fatal("cross-context replay accepted")
				}
			})
		})
	}
}
