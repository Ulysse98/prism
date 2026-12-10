package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"prism/internal/compute"
	"prism/internal/mempool"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

// Regression test: the first authenticated commitment
// must survive changes in the payment transaction nonce.
func TestQPB07ANonceDriftAudit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux nonce drift laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	for _, tc := range []struct {
		name       string
		substitute bool
	}{
		{"SameEvidence", false},
		{"DifferentEvidence", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}

			chain, pos, wallets, err := createNode()
			if err != nil {
				t.Fatal(err)
			}

			alice := wallets["Alice"]
			bob := wallets["Bob"]

			if alice == nil || bob == nil {
				t.Fatal("missing test wallets")
			}

			if err := storage.Save(
				dir, chain, pos, wallets,
			); err != nil {
				t.Fatal(err)
			}

			owner, err := acquirePrismAPIRuntimeLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Release()

			market, err := compute.NewPersistentMarketplace(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer market.Close()

			policy := usefulwork.QuantumQuorumPolicy{
				Model:             "ghz-ideal-v1",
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
					policy.AuthorizedVerifiers, w.Address,
				)
			}

			const epoch uint64 = 7

			policyPath := filepath.Join(
				dir, "policy-7.json",
			)

			writeQuantumCrashJSONV071(
				t, policyPath, policy,
			)

			config, err := configureQuantumCoherenceStartupV1(
				dir, policyPath, epoch,
				"127.0.0.1", true, true, market,
			)
			if err != nil {
				t.Fatal(err)
			}

			task, err := usefulwork.NewQuantumSimulationTask(
				3, 4096,
			)
			if err != nil {
				t.Fatal(err)
			}

			job, err := market.Create(
				task, "Alice", 31, 600001,
			)
			if err != nil {
				t.Fatal(err)
			}

			job, err = market.Claim(
				job.ID, bob.Address,
			)
			if err != nil {
				t.Fatal(err)
			}

			genesis := chain.Blocks[0].Hash

			proof, err := usefulwork.ExecuteCompute(
				task, job.ID, p2p.MakeChainID(genesis),
				genesis, bob,
			)
			if err != nil {
				t.Fatal(err)
			}

			evidenceA := usefulwork.GHZCoherenceEvidenceV1{
				Shots: 4096,
				Counts: [5][8]uint64{
					{2048, 0, 0, 0, 0, 0, 0, 2048},
					{1024, 0, 0, 1024, 0, 1024, 1024, 0},
					{0, 1024, 1024, 0, 1024, 0, 0, 1024},
					{0, 1024, 1024, 0, 1024, 0, 0, 1024},
					{0, 1024, 1024, 0, 1024, 0, 0, 1024},
				},
			}

			evidenceB := evidenceA

			evidenceB.Counts[1][0] += 256
			evidenceB.Counts[1][3] -= 256

			sign := func(
				e usefulwork.GHZCoherenceEvidenceV1,
			) quantumCoherenceBundleV1 {
				t.Helper()

				b := quantumCoherenceBundleV1{
					Evidence: e,
				}

				for _, v := range verifiers[:2] {
					a, err :=
						usefulwork.SignGHZCoherenceAuthorizationV1(
							proof, e, v, policy, epoch,
						)
					if err != nil {
						t.Fatal(err)
					}

					b.Authorizations = append(
						b.Authorizations, a,
					)
				}

				result, err :=
					usefulwork.VerifyGHZCoherenceQuorumV1(
						proof, e, b.Authorizations,
						policy, epoch,
					)

				if err != nil || !result.Accepted {
					t.Fatalf(
						"invalid fixture: %+v %v",
						result, err,
					)
				}

				return b
			}

			bundleA := sign(evidenceA)
			bundleB := sign(evidenceB)

			api := &apiServer{
				dataPath:                dir,
				computeMarket:           market,
				quantumStrictSettlement: config,
			}

			pool := mempool.New()

			nonce1, err := pool.NextNonce(
				alice.Address, chain,
			)
			if err != nil {
				t.Fatal(err)
			}

			tx1, err := signLocalWalletTransferV2(
				chain, alice, bob.Address,
				job.Reward, nonce1,
			)
			if err != nil {
				t.Fatal(err)
			}

			initialCommitment := quantumCoherenceAuthorizationRecordV1{
				Version:        quantumCoherenceRecordVersionV1,
				JobID:          job.ID,
				ProofID:        proof.ID,
				TxID:           tx1.ID,
				Epoch:          epoch,
				Policy:         policy,
				Evidence:       bundleA.Evidence,
				Authorizations: bundleA.Authorizations,
			}

			api.stateMu.Lock()
			err = ensureQuantumCoherenceJobCommitmentV1(
				dir, initialCommitment, proof,
			)
			api.stateMu.Unlock()

			if err != nil {
				t.Fatal(err)
			}

			commitmentPath, err := quantumCoherenceJobPathV1(
				dir, job.ID,
			)
			if err != nil {
				t.Fatal(err)
			}

			commitmentBytes, err := os.ReadFile(commitmentPath)
			if err != nil {
				t.Fatal(err)
			}

			initialTxPath, err := quantumCoherenceAuthorizationPathV1(
				dir, tx1.ID,
			)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := os.Lstat(initialTxPath); !os.IsNotExist(err) {
				t.Fatal("job commitment prematurely published transaction record")
			}

			api.stateMu.Lock()
			err = prepareQuantumCoherenceAuthorizationV1(
				dir, job.ID, tx1.ID, proof, bundleB, *config,
			)
			api.stateMu.Unlock()

			if err == nil ||
				!strings.Contains(err.Error(), "job coherence commitment conflict") {
				t.Fatalf("commitment-only conflict accepted: %v", err)
			}

			if _, err := os.Lstat(initialTxPath); !os.IsNotExist(err) {
				t.Fatal("conflicting evidence published transaction record")
			}

			t.Log("PASS: commitment-only intermediate state protected")

			// Reproduce the durable state immediately
			// after authorization and before payment.
			err = func() error {
				api.stateMu.Lock()
				defer api.stateMu.Unlock()

				return prepareQuantumCoherenceAuthorizationV1(
					dir, job.ID, tx1.ID, proof,
					bundleA, *config,
				)
			}()
			if err != nil {
				t.Fatal(err)
			}

			path1, err :=
				quantumCoherenceAuthorizationPathV1(
					dir, tx1.ID,
				)
			if err != nil {
				t.Fatal(err)
			}

			original, err := os.ReadFile(path1)
			if err != nil {
				t.Fatal(err)
			}

			record, err :=
				verifyQuantumHistoricalCoherenceV1(
					dir, job.ID, tx1.ID, proof,
				)

			if err != nil || record.Evidence != evidenceA {
				t.Fatal("invalid original orphan")
			}

			// An unrelated legitimate transfer consumes
			// the original nonce before settlement retry.
			transfer, err := signLocalWalletTransferV2(
				chain, alice, bob.Address, 1, nonce1,
			)
			if err != nil {
				t.Fatal(err)
			}

			if transfer.ID == tx1.ID {
				t.Fatal("independent transfer fixture invalid")
			}

			if err := pool.Add(
				transfer, chain,
			); err != nil {
				t.Fatal(err)
			}

			tip := chain.Blocks[len(chain.Blocks)-1]

			proposer, err := pos.SelectProposer(
				tip.Hash, tip.Height+1,
			)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := chain.AddBlock(
				pool.Transactions(),
				nil,
				proposer.Address,
				pos,
			); err != nil {
				t.Fatal(err)
			}

			if err := api.saveState(
				chain, pos, wallets,
			); err != nil {
				t.Fatal(err)
			}

			// Compute the new canonical bounty transaction.
			nonce2, err := mempool.New().NextNonce(
				alice.Address, chain,
			)
			if err != nil {
				t.Fatal(err)
			}

			tx2, err := signLocalWalletTransferV2(
				chain, alice, bob.Address,
				job.Reward, nonce2,
			)
			if err != nil {
				t.Fatal(err)
			}

			if nonce2 != nonce1+1 || tx2.ID == tx1.ID {
				t.Fatal("nonce drift fixture failed")
			}

			t.Logf(
				"NONCE DRIFT CONFIRMED: %d -> %d",
				nonce1, nonce2,
			)

			t.Logf("Orphan TxID: %s", tx1.ID)
			t.Logf("Retry TxID:  %s", tx2.ID)

			beforeBlocks := len(chain.Blocks)
			beforeTip := chain.Blocks[beforeBlocks-1].Hash

			if err := os.WriteFile(
				commitmentPath, []byte("corrupt\n"), 0600,
			); err != nil {
				t.Fatal(err)
			}

			_, corruptErr := settleComputeJobAtCoherenceBoundaryV1(
				api, job.ID, proof, nil, &bundleA, nil,
			)

			if err := os.WriteFile(
				commitmentPath, commitmentBytes, 0600,
			); err != nil {
				t.Fatal(err)
			}

			if corruptErr == nil {
				t.Fatal("corrupt commitment allowed fresh payment")
			}

			checkChain, _, _, err := api.loadState()

			if err != nil ||
				len(checkChain.Blocks) != beforeBlocks ||
				checkChain.Blocks[beforeBlocks-1].Hash != beforeTip {
				t.Fatal("corrupt commitment changed chain")
			}

			checkJob, err := market.Get(job.ID)

			if err != nil ||
				checkJob.Status != compute.JobStatusClaimed ||
				checkJob.ProofID != "" {
				t.Fatal("corrupt commitment changed marketplace")
			}

			newPath, err := quantumCoherenceAuthorizationPathV1(
				dir, tx2.ID,
			)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := os.Lstat(newPath); !os.IsNotExist(err) {
				t.Fatal("corrupt commitment published authorization")
			}

			t.Log("PASS: corrupt job commitment rejected")

			selected := bundleA

			if tc.substitute {
				selected = bundleB
			}

			result, err :=
				settleComputeJobAtCoherenceBoundaryV1(
					api, job.ID, proof, nil,
					&selected, nil,
				)

			// A secure implementation may reject a
			// conflicting authorization across TxIDs.
			if err != nil {
				if !tc.substitute {
					t.Fatalf(
						"same evidence retry failed: %v",
						err,
					)
				}

				if !strings.Contains(
					err.Error(), "job coherence commitment conflict",
				) {
					t.Fatalf("unexpected rejection: %v", err)
				}

				c, _, _, loadErr := api.loadState()

				if loadErr != nil ||
					len(c.Blocks) != beforeBlocks ||
					c.Blocks[beforeBlocks-1].Hash != beforeTip {
					t.Fatal("rejected retry modified chain")
				}

				j, getErr := market.Get(job.ID)

				if getErr != nil ||
					j.Status != compute.JobStatusClaimed ||
					j.ProofID != "" {
					t.Fatal("rejected retry modified marketplace")
				}

				raw, readErr := os.ReadFile(path1)

				if readErr != nil ||
					!bytes.Equal(raw, original) {
					t.Fatal("original orphan changed")
				}

				path2, pathErr :=
					quantumCoherenceAuthorizationPathV1(
						dir, tx2.ID,
					)

				if pathErr != nil {
					t.Fatal(pathErr)
				}

				if _, err := os.Lstat(path2); !os.IsNotExist(err) {
					t.Fatal("rejected retry published new record")
				}

				t.Logf(
					"PASS: conflicting evidence rejected after nonce drift: %v",
					err,
				)
				return
			}

			if tc.substitute {
				t.Fatal("SECURITY REGRESSION: conflicting evidence accepted")
			}

			if result.Recovered ||
				result.SettlementTxID != tx2.ID ||
				result.Job.Status != compute.JobStatusVerified ||
				result.BountyReward != job.Reward {
				t.Fatalf(
					"unexpected settlement: %+v",
					result,
				)
			}

			current, err :=
				verifyQuantumHistoricalCoherenceV1(
					dir, job.ID, tx2.ID, proof,
				)

			if err != nil ||
				current.Evidence != selected.Evidence {
				t.Fatal("new durable authorization invalid")
			}

			raw, err := os.ReadFile(path1)

			if err != nil ||
				!bytes.Equal(raw, original) {
				t.Fatal("original orphan changed")
			}

			c, validators, _, err := api.loadState()
			if err != nil {
				t.Fatal(err)
			}

			if !c.ValidateChain(validators) ||
				len(c.Blocks) != beforeBlocks+1 {
				t.Fatal("unexpected committed chain")
			}

			proofs, oldPayments, newPayments := 0, 0, 0

			for _, block := range c.Blocks {
				for _, p := range block.UsefulWork {
					if p.JobID == job.ID {
						proofs++

						if p.ID != proof.ID {
							t.Fatal("unexpected proof")
						}
					}
				}

				for _, tx := range block.Transactions {
					switch tx.ID {
					case tx1.ID:
						oldPayments++

					case tx2.ID:
						newPayments++

						if tx.Amount != job.Reward ||
							tx.From != alice.Address ||
							tx.To != bob.Address {
							t.Fatal("invalid bounty")
						}
					}
				}
			}

			if proofs != 1 ||
				oldPayments != 0 ||
				newPayments != 1 {
				t.Fatalf(
					"proofs=%d old=%d new=%d",
					proofs, oldPayments, newPayments,
				)
			}

			rawCommitment, err := os.ReadFile(commitmentPath)

			if err != nil ||
				!bytes.Equal(rawCommitment, commitmentBytes) {
				t.Fatal("immutable job commitment changed")
			}

			// A committed payment cannot be recovered when
			// its job commitment is missing.
			backup := commitmentPath + ".backup"

			if err := os.Rename(commitmentPath, backup); err != nil {
				t.Fatal(err)
			}

			_, missingErr := settleComputeJobAtCoherenceBoundaryV1(
				api, job.ID, proof, nil, nil, nil,
			)

			if err := os.Rename(backup, commitmentPath); err != nil {
				t.Fatal(err)
			}

			if missingErr == nil {
				t.Fatal("missing commitment allowed historical recovery")
			}

			t.Log("PASS: missing job commitment rejected during recovery")

			recovered, err := settleComputeJobAtCoherenceBoundaryV1(
				api, job.ID, proof, nil, nil, nil,
			)

			if err != nil || !recovered.Recovered ||
				recovered.SettlementTxID != tx2.ID {
				t.Fatalf("historical recovery failed: %+v %v", recovered, err)
			}

			finalChain, _, _, err := api.loadState()

			if err != nil ||
				len(finalChain.Blocks) != len(c.Blocks) ||
				finalChain.Blocks[len(c.Blocks)-1].Hash != c.Blocks[len(c.Blocks)-1].Hash {
				t.Fatal("historical recovery changed chain")
			}

			t.Log("PASS: same evidence settled after nonce drift")
			t.Log("PASS: immutable job commitment preserved")

			t.Log(
				"ECONOMIC INVARIANT PASS: one proof, one bounty",
			)
		})
	}
}
