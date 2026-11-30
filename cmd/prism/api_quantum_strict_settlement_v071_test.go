package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"prism/internal/compute"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQuantumStrictSettlementV071(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux durable strict settlement laboratory")
	}
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	for _, tc := range []struct {
		model  string
		qubits uint64
	}{
		{"bell-ideal-v1", 2},
		{"ghz-ideal-v1", 3},
	} {
		t.Run(tc.model, func(t *testing.T) {
			chain, pos, wallets, err := createNode()
			if err != nil {
				t.Fatal(err)
			}

			alice := wallets["Alice"]
			bob := wallets["Bob"]

			if alice == nil || bob == nil {
				t.Fatal("missing wallets")
			}

			dir := t.TempDir()

			if err := storage.Save(
				dir, chain, pos, wallets,
			); err != nil {
				t.Fatal(err)
			}

			market, err := compute.NewPersistentMarketplace(dir)
			if err != nil {
				t.Fatal(err)
			}
			registerComputeMarketplaceCleanup(t, market)

			task, err := usefulwork.NewQuantumSimulationTask(
				tc.qubits, 4096,
			)
			if err != nil {
				t.Fatal(err)
			}

			job, err := market.Create(task, "Alice", 31, 540001)
			if err != nil {
				t.Fatal(err)
			}

			job, err = market.Claim(job.ID, bob.Address)
			if err != nil {
				t.Fatal(err)
			}

			genesis := chain.Blocks[0].Hash

			proof, err := usefulwork.ExecuteCompute(
				task,
				job.ID,
				p2p.MakeChainID(genesis),
				genesis,
				bob,
			)
			if err != nil {
				t.Fatal(err)
			}

			policy := usefulwork.QuantumQuorumPolicy{
				Model:             tc.model,
				RequiredApprovals: 2,
			}

			var verifiers []*wallet.Wallet

			for i := 0; i < 3; i++ {
				w, err := wallet.New()
				if err != nil {
					t.Fatal(err)
				}
				verifiers = append(verifiers, w)
				policy.AuthorizedVerifiers = append(
					policy.AuthorizedVerifiers,
					w.Address,
				)
			}

			const epoch uint64 = 7

			fingerprint, err :=
				usefulwork.QuantumAuditPolicyFingerprint(policy)
			if err != nil {
				t.Fatal(err)
			}

			if err := recordQuantumPolicyEpoch(
				dir,
				quantumStrictEpochJournalName,
				epoch,
				fingerprint,
			); err != nil {
				t.Fatal(err)
			}

			journalPath := filepath.Join(
				dir, quantumStrictEpochJournalName,
			)

			api := &apiServer{
				dataPath:      dir,
				computeMarket: market,
				quantumStrictSettlement: &quantumStrictSettlementConfig{
					Policy: policy,
					Epoch:  epoch,
				},
			}

			sign := func(
				index int,
				e uint64,
			) usefulwork.QuantumSettlementReport {
				t.Helper()

				r, err := usefulwork.SignQuantumSettlementReport(
					proof, verifiers[index], policy, e,
				)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}

			a, b := sign(0, epoch), sign(1, epoch)

			valid := []usefulwork.QuantumSettlementReport{a, b}

			snapshot := func(t *testing.T) []any {
				t.Helper()

				c, _, _, err := api.loadState()
				if err != nil {
					t.Fatal(err)
				}

				j, err := market.Get(job.ID)
				if err != nil {
					t.Fatal(err)
				}

				supply, err := c.TotalSupply()
				if err != nil {
					t.Fatal(err)
				}

				ab, err := c.BalanceOf(alice.Address)
				if err != nil {
					t.Fatal(err)
				}

				bb, err := c.BalanceOf(bob.Address)
				if err != nil {
					t.Fatal(err)
				}

				tip := c.Blocks[len(c.Blocks)-1]

				return []any{
					len(c.Blocks),
					tip.Height,
					tip.Hash,
					supply,
					ab,
					bb,
					j.Status,
					j.ProofID,
					c.HasRewardedUsefulWorkTask(task.ID),
				}
			}

			reject := func(
				t *testing.T,
				reports []usefulwork.QuantumSettlementReport,
			) {
				t.Helper()

				before := snapshot(t)

				_, err := settleComputeJobWithQuantumReports(
					api, job.ID, proof, reports,
				)
				if err == nil {
					t.Fatal("invalid settlement accepted")
				}

				if !reflect.DeepEqual(before, snapshot(t)) {
					t.Fatal("rejected settlement mutated state")
				}

				t.Logf("REJECT: %v; state unchanged", err)
			}

			t.Run("LegacyBypass", func(t *testing.T) {
				before := snapshot(t)

				_, err := settleComputeJob(api, job.ID, proof)
				if err == nil {
					t.Fatal("legacy path bypassed strict policy")
				}

				if !reflect.DeepEqual(before, snapshot(t)) {
					t.Fatal("legacy rejection mutated state")
				}
			})

			t.Run("MissingReports", func(t *testing.T) {
				reject(t, nil)
			})

			t.Run("Insufficient", func(t *testing.T) {
				reject(t, []usefulwork.QuantumSettlementReport{a})
			})

			t.Run("Duplicate", func(t *testing.T) {
				reject(t, []usefulwork.QuantumSettlementReport{a, a})
			})

			t.Run("StaleEpoch", func(t *testing.T) {
				reject(t, []usefulwork.QuantumSettlementReport{
					sign(0, epoch-1),
					sign(1, epoch-1),
				})
			})

			t.Run("AuditReplay", func(t *testing.T) {
				bad := b
				bad.Signature = bad.Bound.Signature

				reject(t, []usefulwork.QuantumSettlementReport{a, bad})
			})

			t.Run("UnauthorizedVerifier", func(t *testing.T) {
				outsider, err := wallet.New()
				if err != nil {
					t.Fatal(err)
				}

				rogue := policy
				rogue.AuthorizedVerifiers = []string{
					verifiers[0].Address,
					outsider.Address,
					verifiers[2].Address,
				}

				report, err := usefulwork.SignQuantumSettlementReport(
					proof, outsider, rogue, epoch,
				)
				if err != nil {
					t.Fatal(err)
				}

				reject(t, []usefulwork.QuantumSettlementReport{
					a, report,
				})
			})

			t.Run("DowngradedPolicy", func(t *testing.T) {
				weak := policy
				weak.RequiredApprovals = 1

				report, err := usefulwork.SignQuantumSettlementReport(
					proof, verifiers[0], weak, epoch,
				)
				if err != nil {
					t.Fatal(err)
				}

				reject(t, []usefulwork.QuantumSettlementReport{
					report, b,
				})
			})

			t.Run("ForeignJobAuthorization", func(t *testing.T) {
				other, err := usefulwork.ExecuteCompute(
					task,
					job.ID+"-other",
					p2p.MakeChainID(genesis),
					genesis,
					bob,
				)
				if err != nil {
					t.Fatal(err)
				}

				var foreign []usefulwork.QuantumSettlementReport

				for _, verifier := range verifiers[:2] {
					r, err := usefulwork.SignQuantumSettlementReport(
						other, verifier, policy, epoch,
					)
					if err != nil {
						t.Fatal(err)
					}

					foreign = append(foreign, r)
				}

				// Ensure this is a genuine authorized proof,
				// not a malformed attack fixture.
				q, err := usefulwork.VerifyQuantumSettlementQuorum(
					other, foreign, policy, epoch,
				)
				if err != nil || !q.Accepted {
					t.Fatalf("invalid fixture: %+v %v", q, err)
				}

				// Foreign reports must not authorize this proof.
				reject(t, foreign)

				// A fully authorized foreign proof must not
				// settle the current marketplace job either.
				before := snapshot(t)

				_, err = settleComputeJobWithQuantumReports(
					api, job.ID, other, foreign,
				)
				if err == nil {
					t.Fatal("foreign authorized proof accepted")
				}

				if !reflect.DeepEqual(before, snapshot(t)) {
					t.Fatal("foreign proof mutated state")
				}

				t.Logf("REJECT: %v; state unchanged", err)
			})

			completeHTTP := func(
				t *testing.T,
				reports []usefulwork.QuantumSettlementReport,
			) *httptest.ResponseRecorder {
				t.Helper()

				data, err := json.Marshal(apiComputeCompleteJobRequest{
					Proof:                    proof,
					QuantumSettlementReports: reports,
				})
				if err != nil {
					t.Fatal(err)
				}

				req := httptest.NewRequest(
					http.MethodPost,
					"/api/v1/compute/jobs/"+job.ID+"/complete",
					bytes.NewReader(data),
				)

				rec := httptest.NewRecorder()
				api.handleComputeJobAction(rec, req)
				return rec
			}

			t.Run("HTTPStrictJSON", func(t *testing.T) {
				data, err := json.Marshal(apiComputeCompleteJobRequest{
					Proof:                    proof,
					QuantumSettlementReports: valid,
				})
				if err != nil {
					t.Fatal(err)
				}

				tests := []struct {
					name string
					body []byte
				}{
					{
						"TrailingObject",
						append(append([]byte(nil), data...), []byte(` {}`)...),
					},
					{
						"InjectedPolicy",
						append(
							append([]byte(nil), data[:len(data)-1]...),
							[]byte(`,"policy":{"RequiredApprovals":1}}`)...,
						),
					},
					{
						"OversizedBody",
						append(
							append([]byte(nil), data...),
							bytes.Repeat([]byte(" "), 65537)...,
						),
					},
				}

				for _, tc := range tests {
					t.Run(tc.name, func(t *testing.T) {
						before := snapshot(t)

						req := httptest.NewRequest(
							http.MethodPost,
							"/api/v1/compute/jobs/"+job.ID+"/complete",
							bytes.NewReader(tc.body),
						)

						rec := httptest.NewRecorder()

						api.handleComputeJobAction(rec, req)

						if rec.Code != http.StatusBadRequest {
							t.Fatalf(
								"unexpected HTTP status: %d %s",
								rec.Code, rec.Body.String(),
							)
						}

						if !reflect.DeepEqual(before, snapshot(t)) {
							t.Fatal("invalid JSON mutated economic state")
						}

						t.Logf("REJECT HTTP %d; state unchanged", rec.Code)
					})
				}
			})

			t.Run("HTTPMissingQuorum", func(t *testing.T) {
				before := snapshot(t)
				rec := completeHTTP(t, nil)

				if rec.Code != http.StatusBadRequest {
					t.Fatalf("unexpected HTTP status: %d %s",
						rec.Code, rec.Body.String())
				}

				if !reflect.DeepEqual(before, snapshot(t)) {
					t.Fatal("HTTP rejection mutated state")
				}
			})

			var firstTxID string

			t.Run("MissingActiveHistory", func(t *testing.T) {
				backup := journalPath + ".backup"

				if err := os.Rename(journalPath, backup); err != nil {
					t.Fatal(err)
				}

				defer func() {
					if err := os.Rename(backup, journalPath); err != nil {
						t.Fatal(err)
					}
				}()

				reject(t, valid)
			})

			t.Run("AuthorizedSettlement", func(t *testing.T) {
				rec := completeHTTP(t, valid)

				if rec.Code != http.StatusOK {
					t.Fatalf("HTTP settlement failed: %d %s",
						rec.Code, rec.Body.String())
				}

				j, err := market.Get(job.ID)
				if err != nil {
					t.Fatal(err)
				}

				if j.Status != compute.JobStatusVerified ||
					j.ProofID != proof.ID {
					t.Fatal("job was not correctly verified")
				}

				c, _, _, err := api.loadState()
				if err != nil {
					t.Fatal(err)
				}

				if !c.HasRewardedUsefulWorkTask(task.ID) {
					t.Fatal("proof not rewarded on chain")
				}

				var response struct {
					Block          uint64 `json:"block"`
					BountyReward   uint64 `json:"bountyReward"`
					SettlementTxID string `json:"settlementTxId"`
					Recovered      bool   `json:"recovered"`
				}

				if err := json.Unmarshal(
					rec.Body.Bytes(), &response,
				); err != nil {
					t.Fatal(err)
				}

				if response.BountyReward != job.Reward ||
					response.SettlementTxID == "" ||
					response.Recovered {
					t.Fatalf("unexpected settlement: %+v", response)
				}

				firstTxID = response.SettlementTxID

				record, err :=
					verifyQuantumHistoricalSettlementAuthorization(
						dir, job.ID, firstTxID, proof,
					)

				if err != nil ||
					record.Epoch != epoch ||
					record.TxID != firstTxID {
					t.Fatalf("missing durable authorization: %v", err)
				}

				t.Log("PASS: committed transaction has durable authorization")

				proofCount := 0
				bountyCount := 0

				for _, block := range c.Blocks {
					for _, p := range block.UsefulWork {
						if p.ID == proof.ID {
							proofCount++

							if block.Height != response.Block {
								t.Fatal("proof block mismatch")
							}
						}
					}

					for _, tx := range block.Transactions {
						if tx.ID != firstTxID {
							continue
						}

						bountyCount++

						if tx.From != alice.Address ||
							tx.To != bob.Address ||
							tx.Amount != job.Reward ||
							block.Height != response.Block {
							t.Fatal("invalid bounty transaction")
						}
					}
				}

				if proofCount != 1 || bountyCount != 1 {
					t.Fatalf(
						"proof count=%d bounty count=%d",
						proofCount, bountyCount,
					)
				}

				t.Logf(
					"ECONOMIC PASS: one proof, one bounty of %d PRISM",
					job.Reward,
				)

				t.Logf("ACCEPT: %s", rec.Body.String())
			})

			t.Run("HistoricalRetryWithoutReports", func(t *testing.T) {
				before := snapshot(t)

				result, err := settleComputeJob(
					api, job.ID, proof,
				)

				if err != nil ||
					!result.Recovered ||
					result.SettlementTxID != firstTxID {
					t.Fatalf("historical recovery failed: %v", err)
				}

				if !reflect.DeepEqual(before, snapshot(t)) {
					t.Fatal("historical retry mutated economic state")
				}

				t.Log("RECOVERED: trusted authorization without new reports")
			})

			t.Run("MissingDurableAuthorization", func(t *testing.T) {
				path, err := quantumAuthorizationPath(
					dir, firstTxID,
				)
				if err != nil {
					t.Fatal(err)
				}

				backup := path + ".backup"

				if err := os.Rename(path, backup); err != nil {
					t.Fatal(err)
				}

				defer func() {
					if err := os.Rename(backup, path); err != nil {
						t.Fatal(err)
					}
				}()

				reject(t, nil)
				reject(t, valid)
			})

			t.Run("AuthorizedIdempotentRetry", func(t *testing.T) {
				before := snapshot(t)

				result, err := settleComputeJobWithQuantumReports(
					api, job.ID, proof, valid,
				)
				if err != nil {
					t.Fatal(err)
				}

				if !result.Recovered ||
					result.SettlementTxID != firstTxID || firstTxID == "" {
					t.Fatal("expected settlement recovery")
				}

				if !reflect.DeepEqual(before, snapshot(t)) {
					t.Fatal("retry mutated economic state")
				}

				t.Log("RECOVERED: no duplicate payment")
			})

			t.Run("HistoricalRecoveryAfterRotation", func(t *testing.T) {
				rotated := policy
				rotated.RequiredApprovals = 3

				fingerprint, err :=
					usefulwork.QuantumAuditPolicyFingerprint(rotated)
				if err != nil {
					t.Fatal(err)
				}

				if err := recordQuantumPolicyEpoch(
					dir,
					quantumStrictEpochJournalName,
					epoch+1,
					fingerprint,
				); err != nil {
					t.Fatal(err)
				}

				restarted := &apiServer{
					dataPath:      dir,
					computeMarket: market,
					quantumStrictSettlement: &quantumStrictSettlementConfig{
						Policy: rotated,
						Epoch:  epoch + 1,
					},
				}

				before := snapshot(t)

				// A stale in-memory configuration is rejected.
				if _, err := settleComputeJob(
					api, job.ID, proof,
				); err == nil {
					t.Fatal("stale active configuration accepted")
				}

				// Supplied reports must match the active epoch.
				if _, err := settleComputeJobWithQuantumReports(
					restarted, job.ID, proof, valid,
				); err == nil {
					t.Fatal("stale submitted reports accepted")
				}

				// Without submitted reports, the historical
				// authorization can recover an existing payment.
				result, err := settleComputeJob(
					restarted, job.ID, proof,
				)

				if err != nil ||
					!result.Recovered ||
					result.SettlementTxID != firstTxID {
					t.Fatalf("rotated recovery failed: %v", err)
				}

				if !reflect.DeepEqual(before, snapshot(t)) {
					t.Fatal("rotated recovery mutated economic state")
				}

				t.Log("RECOVERED: epoch 7 payment under epoch 8 policy")
			})
		})
	}
}
