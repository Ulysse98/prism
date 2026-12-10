package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"prism/internal/compute"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

type qpb06aCrashFixture struct {
	JobID  string
	Proof  usefulwork.Proof
	Bundle quantumCoherenceBundleV1
}

// Runs only in the isolated child test process.
func TestQPB06AForcedCrashHelper(t *testing.T) {
	dir := os.Getenv("PRISM_TEST_QPB06A_DIR")
	stage := os.Getenv("PRISM_TEST_QPB06A_STAGE")

	if dir == "" || stage == "" {
		t.Skip("isolated crash subprocess")
	}

	if runtime.GOOS != "linux" {
		t.Fatal("Linux required")
	}

	if stage != "after-authorization" &&
		stage != "after-chain-save" {
		t.Fatal("invalid crash boundary")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	data, err := os.ReadFile(
		filepath.Join(dir, "qpb06a-fixture.json"),
	)
	if err != nil {
		t.Fatal(err)
	}

	var fixture qpb06aCrashFixture

	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}

	lock, err := acquirePrismAPIRuntimeLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	market, err := compute.NewPersistentMarketplace(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer market.Close()

	config, err := configureQuantumCoherenceStartupV1(
		dir,
		filepath.Join(dir, "policy-7.json"),
		7,
		"127.0.0.1",
		true,
		false,
		market,
	)
	if err != nil {
		t.Fatal(err)
	}

	api := &apiServer{
		dataPath:                dir,
		computeMarket:           market,
		quantumStrictSettlement: config,
	}

	_, err = settleComputeJobAtCoherenceBoundaryV1(
		api,
		fixture.JobID,
		fixture.Proof,
		nil,
		&fixture.Bundle,
		func(boundary string) {
			if boundary != stage {
				return
			}

			fmt.Println("QPB06A KILL BOUNDARY:", boundary)

			// Terminate only this test subprocess.
			// No deferred cleanup can execute.
			self, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}

			if err := self.Kill(); err != nil {
				t.Fatal(err)
			}
		},
	)

	t.Fatalf("forced crash boundary not reached: %v", err)
}

func TestQPB06ACrashRecovery(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux crash laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	for _, tc := range []struct {
		name   string
		stage  string
		rotate bool
	}{
		{
			"AuthorizationCrashSameEpoch",
			"after-authorization",
			false,
		},
		{
			"AuthorizationCrashRotatedEpoch",
			"after-authorization",
			true,
		},
		{
			"CommittedBlockCrashSameEpoch",
			"after-chain-save",
			false,
		},
		{
			"CommittedBlockCrashRotatedEpoch",
			"after-chain-save",
			true,
		},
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
				t.Fatal("missing wallets")
			}

			if err := storage.Save(
				dir, chain, pos, wallets,
			); err != nil {
				t.Fatal(err)
			}

			market, err := compute.NewPersistentMarketplace(dir)
			if err != nil {
				t.Fatal(err)
			}

			policy := usefulwork.QuantumQuorumPolicy{
				Model:             "ghz-ideal-v1",
				RequiredApprovals: 2,
			}

			var verifiers []*wallet.Wallet

			for i := 0; i < 3; i++ {
				v, err := wallet.New()
				if err != nil {
					t.Fatal(err)
				}

				verifiers = append(verifiers, v)

				policy.AuthorizedVerifiers = append(
					policy.AuthorizedVerifiers, v.Address,
				)
			}

			policy7 := filepath.Join(dir, "policy-7.json")

			writeQuantumCrashJSONV071(t, policy7, policy)

			owner, err := acquirePrismAPIRuntimeLock(dir)
			if err != nil {
				t.Fatal(err)
			}

			config, err := configureQuantumCoherenceStartupV1(
				dir, policy7, 7, "127.0.0.1",
				true, true, market,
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
				task, "Alice", 31, 580001,
			)
			if err != nil {
				t.Fatal(err)
			}

			job, err = market.Claim(job.ID, bob.Address)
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

			evidence := usefulwork.GHZCoherenceEvidenceV1{
				Shots: 4096,
				Counts: [5][8]uint64{
					{2048, 0, 0, 0, 0, 0, 0, 2048},
					{1024, 0, 0, 1024, 0, 1024, 1024, 0},
					{0, 1024, 1024, 0, 1024, 0, 0, 1024},
					{0, 1024, 1024, 0, 1024, 0, 0, 1024},
					{0, 1024, 1024, 0, 1024, 0, 0, 1024},
				},
			}

			sign := func(
				p usefulwork.QuantumQuorumPolicy,
				epoch uint64,
			) quantumCoherenceBundleV1 {
				t.Helper()

				b := quantumCoherenceBundleV1{
					Evidence: evidence,
				}

				for _, v := range verifiers[:p.RequiredApprovals] {
					auth, err :=
						usefulwork.SignGHZCoherenceAuthorizationV1(
							proof, evidence, v, p, epoch,
						)
					if err != nil {
						t.Fatal(err)
					}

					b.Authorizations = append(
						b.Authorizations, auth,
					)
				}

				return b
			}

			bundle := sign(policy, 7)

			api := &apiServer{
				dataPath:                dir,
				computeMarket:           market,
				quantumStrictSettlement: config,
			}

			snapshot := func(a *apiServer) []any {
				t.Helper()

				c, _, _, err := a.loadState()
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

				return []any{
					len(c.Blocks),
					c.Blocks[len(c.Blocks)-1].Hash,
					supply, ab, bb,
					c.HasRewardedUsefulWorkTask(task.ID),
				}
			}

			initial := snapshot(api)

			writeQuantumCrashJSONV071(
				t,
				filepath.Join(dir, "qpb06a-fixture.json"),
				qpb06aCrashFixture{
					JobID:  job.ID,
					Proof:  proof,
					Bundle: bundle,
				},
			)

			if err := market.Close(); err != nil {
				t.Fatal(err)
			}

			probeQuantumStrictRuntimeLockV071(t, dir)

			if err := owner.Release(); err != nil {
				t.Fatal(err)
			}

			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(
				context.Background(), 30*time.Second,
			)
			defer cancel()

			cmd := exec.CommandContext(
				ctx,
				exe,
				"-test.run=^TestQPB06AForcedCrashHelper$",
				"-test.v",
			)

			cmd.Env = append(
				os.Environ(),
				"PRISM_TEST_QPB06A_DIR="+dir,
				"PRISM_TEST_QPB06A_STAGE="+tc.stage,
			)

			output, err := cmd.CombinedOutput()

			var exit *exec.ExitError

			if ctx.Err() != nil ||
				!errors.As(err, &exit) ||
				exit.ExitCode() != -1 ||
				!bytes.Contains(
					output,
					[]byte("QPB06A KILL BOUNDARY: "+tc.stage),
				) {
				t.Fatalf(
					"unexpected child termination: %v\n%s",
					err, output,
				)
			}

			t.Logf("FORCED CRASH CONFIRMED: %s", tc.stage)

			lockPath := filepath.Join(
				dir, prismAPIRuntimeLockName,
			)

			info, err := os.Lstat(lockPath)

			if err != nil || !info.IsDir() {
				t.Fatal("crash did not retain runtime lock")
			}

			// A separate process must be refused.
			probeQuantumStrictRuntimeLockV071(t, dir)

			// The child has been killed and reaped.
			// Remove only the lock in our temporary test directory.
			if err := os.Remove(lockPath); err != nil {
				t.Fatal(err)
			}

			recoveryLock, err := acquirePrismAPIRuntimeLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer recoveryLock.Release()

			reopened, err := compute.NewPersistentMarketplace(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()

			stored, err := reopened.Get(job.ID)

			if err != nil ||
				stored.Status != compute.JobStatusClaimed ||
				stored.ProofID != "" {
				t.Fatal("unexpected persisted marketplace state")
			}

			paths, err := filepath.Glob(
				filepath.Join(
					dir, "quantum-coherence-auth-v1-*.json",
				),
			)

			if err != nil || len(paths) != 1 {
				t.Fatalf(
					"expected one durable authorization: %v %v",
					paths, err,
				)
			}

			txID := strings.TrimSuffix(
				strings.TrimPrefix(
					filepath.Base(paths[0]),
					"quantum-coherence-auth-v1-",
				),
				".json",
			)

			originalRecord, err := os.ReadFile(paths[0])
			if err != nil {
				t.Fatal(err)
			}

			activePolicy := policy
			activeEpoch := uint64(7)
			activePath := policy7

			if tc.rotate {
				activeEpoch = 8
				activePolicy.RequiredApprovals = 3

				activePath = filepath.Join(
					dir, "policy-8.json",
				)

				writeQuantumCrashJSONV071(
					t, activePath, activePolicy,
				)
			}

			active, err := configureQuantumCoherenceStartupV1(
				dir, activePath, activeEpoch,
				"127.0.0.1", true, false, reopened,
			)
			if err != nil {
				t.Fatal(err)
			}

			restarted := &apiServer{
				dataPath:                dir,
				computeMarket:           reopened,
				quantumStrictSettlement: active,
			}

			record, err := verifyQuantumHistoricalCoherenceV1(
				dir, job.ID, txID, proof,
			)

			if err != nil ||
				record.Epoch != 7 ||
				record.Evidence != evidence {
				t.Fatalf("historical record invalid: %v", err)
			}

			before := snapshot(restarted)

			settle := func(
				b *quantumCoherenceBundleV1,
			) (apiComputeSettlementResult, error) {
				return settleComputeJobAtCoherenceBoundaryV1(
					restarted, job.ID, proof, nil, b, nil,
				)
			}

			rejectUnchanged := func(
				b *quantumCoherenceBundleV1,
			) {
				t.Helper()

				if _, err := settle(b); err == nil {
					t.Fatal("invalid retry accepted")
				} else {
					t.Logf("REJECT: %v", err)
				}

				if !reflect.DeepEqual(
					before, snapshot(restarted),
				) {
					t.Fatal("rejected retry changed chain")
				}

				j, err := reopened.Get(job.ID)

				if err != nil ||
					j.Status != compute.JobStatusClaimed ||
					j.ProofID != "" {
					t.Fatal("rejected retry changed marketplace")
				}
			}

			if tc.stage == "after-authorization" {
				if !reflect.DeepEqual(initial, before) {
					t.Fatal("pre-payment crash modified chain")
				}

				rejectUnchanged(nil)

				if tc.rotate {
					rejectUnchanged(&bundle)

					fresh := sign(activePolicy, activeEpoch)

					// A valid quorum over different evidence
					// must not renew the existing orphan.
					changed := evidence
					changed.Counts[1][0] += 256
					changed.Counts[1][3] -= 256

					alternate := quantumCoherenceBundleV1{
						Evidence: changed,
					}

					for _, v := range verifiers {
						auth, err :=
							usefulwork.SignGHZCoherenceAuthorizationV1(
								proof, changed, v,
								activePolicy, activeEpoch,
							)
						if err != nil {
							t.Fatal(err)
						}

						alternate.Authorizations = append(
							alternate.Authorizations, auth,
						)
					}

					rejectUnchanged(&alternate)

					archive := paths[0] + ".epoch-7.orphan"

					// An unrelated archive must not be overwritten.
					conflict := []byte("conflicting archive")

					if err := os.WriteFile(
						archive, conflict, 0600,
					); err != nil {
						t.Fatal(err)
					}

					rejectUnchanged(&fresh)

					raw, err := os.ReadFile(archive)
					if err != nil || !bytes.Equal(raw, conflict) {
						t.Fatal("conflicting archive overwritten")
					}

					raw, err = os.ReadFile(paths[0])
					if err != nil ||
						!bytes.Equal(raw, originalRecord) {
						t.Fatal("rejected renewal changed original")
					}

					if err := os.Remove(archive); err != nil {
						t.Fatal(err)
					}

					// Simulate resumption after an interruption
					// immediately following archive publication.
					if err := os.Link(paths[0], archive); err != nil {
						t.Fatal(err)
					}

					if err := syncQuantumAuthorizationDirectory(dir); err != nil {
						t.Fatal(err)
					}

					result, err := settle(&fresh)

					if err != nil ||
						result.Recovered ||
						result.SettlementTxID != txID ||
						result.Job.Status != compute.JobStatusVerified {
						t.Fatalf(
							"renewed settlement failed: %+v %v",
							result, err,
						)
					}

					raw, err = os.ReadFile(archive)

					if err != nil ||
						!bytes.Equal(raw, originalRecord) {
						t.Fatal("historical archive mismatch")
					}

					current, err := verifyQuantumHistoricalCoherenceV1(
						dir, job.ID, txID, proof,
					)

					if err != nil ||
						current.Epoch != activeEpoch ||
						current.Evidence != evidence ||
						len(current.Authorizations) != 3 {
						t.Fatalf(
							"renewed record invalid: %+v %v",
							current, err,
						)
					}

					t.Log("PASS: orphan renewed under active epoch")
					t.Log("PASS: archived original preserved")
				} else {
					result, err := settle(&bundle)

					if err != nil ||
						result.Recovered ||
						result.SettlementTxID != txID ||
						result.Job.Status != compute.JobStatusVerified {
						t.Fatalf(
							"same-epoch retry failed: %+v %v",
							result, err,
						)
					}

					t.Log("PASS: orphan retried under same epoch")
				}

			} else {
				if reflect.DeepEqual(initial, before) {
					t.Fatal("expected committed payment")
				}

				if tc.rotate {
					rejectUnchanged(&bundle)
				}

				result, err := settle(nil)

				if err != nil ||
					!result.Recovered ||
					result.SettlementTxID != txID ||
					result.Job.Status != compute.JobStatusVerified {
					t.Fatalf(
						"committed recovery failed: %+v %v",
						result, err,
					)
				}

				if !reflect.DeepEqual(
					before, snapshot(restarted),
				) {
					t.Fatal("recovery modified economic state")
				}

				t.Log("PASS: committed payment recovered")
			}

			c, validators, _, err := restarted.loadState()
			if err != nil {
				t.Fatal(err)
			}

			if !c.ValidateChain(validators) {
				t.Fatal("recovered chain invalid")
			}

			proofs, payments := 0, 0

			var proofBlock, paymentBlock uint64

			for _, block := range c.Blocks {
				for _, p := range block.UsefulWork {
					if p.ID == proof.ID {
						proofs++
						proofBlock = block.Height
					}
				}

				for _, tx := range block.Transactions {
					if tx.ID != txID {
						continue
					}

					payments++
					paymentBlock = block.Height

					if tx.From != alice.Address ||
						tx.To != bob.Address ||
						tx.Amount != job.Reward {
						t.Fatal("invalid recovered bounty")
					}
				}
			}

			if proofs != 1 ||
				payments != 1 ||
				proofBlock != paymentBlock {
				t.Fatalf(
					"proofs=%d payments=%d",
					proofs, payments,
				)
			}

			committed := snapshot(restarted)

			for i := 0; i < 3; i++ {
				result, err := settle(nil)

				if err != nil ||
					!result.Recovered ||
					result.SettlementTxID != txID ||
					!reflect.DeepEqual(
						committed, snapshot(restarted),
					) {
					t.Fatal("idempotent recovery failed")
				}
			}

			preservedPath := paths[0]

			if tc.stage == "after-authorization" && tc.rotate {
				preservedPath += ".epoch-7.orphan"
			}

			raw, err := os.ReadFile(preservedPath)

			if err != nil ||
				!bytes.Equal(raw, originalRecord) {
				t.Fatal("durable authorization changed")
			}

			t.Log(
				"ECONOMIC INVARIANT PASS: one proof, one bounty",
			)
		})
	}
}
