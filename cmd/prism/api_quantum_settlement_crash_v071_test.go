package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

const quantumCrashExitCodeV071 = 83

type quantumCrashFixtureV071 struct {
	JobID   string
	Proof   usefulwork.Proof
	Reports []usefulwork.QuantumSettlementReport
}

func writeQuantumCrashJSONV071(
	t *testing.T, path string, value any,
) {
	t.Helper()

	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestQuantumStrictRuntimeProbeV071(t *testing.T) {
	dir := os.Getenv("PRISM_TEST_QUANTUM_LOCK_PROBE")
	if dir == "" {
		t.Skip("runtime lock probe helper")
	}

	code := runAPICommand([]string{
		"-data", dir,
		"-host", "127.0.0.1",
		"-quantum-strict-policy",
		filepath.Join(dir, "policy-7.json"),
		"-quantum-strict-epoch", "7",
	})

	if code != 1 {
		t.Fatalf("unexpected API exit code: %d", code)
	}
}

func probeQuantumStrictRuntimeLockV071(
	t *testing.T,
	dir string,
) {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(
		context.Background(), 15*time.Second,
	)
	defer cancel()

	cmd := exec.CommandContext(
		ctx, exe,
		"-test.run=^TestQuantumStrictRuntimeProbeV071$",
		"-test.v",
	)

	cmd.Env = append(
		os.Environ(),
		"PRISM_TEST_QUANTUM_LOCK_PROBE="+dir,
	)

	output, err := cmd.CombinedOutput()

	if err != nil || ctx.Err() != nil ||
		!bytes.Contains(output, []byte("Prism API startup refused:")) ||
		!bytes.Contains(output, []byte("locked or unavailable")) {
		t.Fatalf(
			"API runtime lock probe failed: %v\n%s",
			err, output,
		)
	}

	t.Log("PASS: competing API startup refused")
}

func TestQuantumSettlementCrashHelperV071(t *testing.T) {
	dir := os.Getenv("PRISM_TEST_QUANTUM_CRASH_DIR")
	stage := os.Getenv("PRISM_TEST_QUANTUM_CRASH_STAGE")

	if dir == "" || stage == "" {
		t.Skip("subprocess helper")
	}

	if stage != "after-authorization" &&
		stage != "after-chain-save" {
		t.Fatal("invalid crash stage")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	data, err := os.ReadFile(
		filepath.Join(dir, "crash-fixture.json"),
	)
	if err != nil {
		t.Fatal(err)
	}

	var fixture quantumCrashFixtureV071

	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}

	lock, err := acquirePrismAPIRuntimeLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	config, err := configureQuantumStrictSettlement(
		dir,
		filepath.Join(dir, "policy-7.json"),
		7,
		"127.0.0.1",
	)
	if err != nil {
		t.Fatal(err)
	}

	market, err := compute.NewPersistentMarketplace(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer market.Close()

	api := &apiServer{
		dataPath:                dir,
		computeMarket:           market,
		quantumStrictSettlement: config,
	}

	_, err = settleComputeJobAtBoundary(
		api,
		fixture.JobID,
		fixture.Proof,
		fixture.Reports,
		func(boundary string) {
			if boundary == stage {
				os.Exit(quantumCrashExitCodeV071)
			}
		},
	)

	t.Fatalf("crash boundary not reached: %v", err)
}

func TestQuantumSettlementCrashRecoveryV071(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux subprocess crash laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	for _, tc := range []struct {
		model  string
		qubits uint64
	}{
		{"bell-ideal-v1", 2},
		{"ghz-ideal-v1", 3},
	} {
		for _, stage := range []string{
			"after-authorization",
			"after-chain-save",
		} {
			t.Run(tc.model+"/"+stage, func(t *testing.T) {
				dir := t.TempDir()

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

				market, err := compute.NewPersistentMarketplace(dir)
				if err != nil {
					t.Fatal(err)
				}

				task, err := usefulwork.NewQuantumSimulationTask(
					tc.qubits, 4096,
				)
				if err != nil {
					t.Fatal(err)
				}

				job, err := market.Create(
					task, "Alice", 31, 540001,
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
					task, job.ID,
					p2p.MakeChainID(genesis),
					genesis, bob,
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
					v, err := wallet.New()
					if err != nil {
						t.Fatal(err)
					}
					verifiers = append(verifiers, v)
					policy.AuthorizedVerifiers = append(
						policy.AuthorizedVerifiers, v.Address,
					)
				}

				var reports []usefulwork.QuantumSettlementReport

				for _, v := range verifiers[:2] {
					report, err := usefulwork.SignQuantumSettlementReport(
						proof, v, policy, 7,
					)
					if err != nil {
						t.Fatal(err)
					}
					reports = append(reports, report)
				}

				policy7 := filepath.Join(dir, "policy-7.json")

				writeQuantumCrashJSONV071(t, policy7, policy)

				config, err := configureQuantumStrictSettlement(
					dir, policy7, 7, "127.0.0.1",
				)
				if err != nil {
					t.Fatal(err)
				}

				api := &apiServer{
					dataPath:                dir,
					computeMarket:           market,
					quantumStrictSettlement: config,
				}

				economicSnapshot := func(
					t *testing.T, api *apiServer,
				) []any {
					t.Helper()

					c, _, _, err := api.loadState()
					if err != nil {
						t.Fatal(err)
					}

					supply, err := c.TotalSupply()
					if err != nil {
						t.Fatal(err)
					}

					a, err := c.BalanceOf(alice.Address)
					if err != nil {
						t.Fatal(err)
					}

					b, err := c.BalanceOf(bob.Address)
					if err != nil {
						t.Fatal(err)
					}

					tip := c.Blocks[len(c.Blocks)-1]

					return []any{
						len(c.Blocks), tip.Height,
						tip.Hash, supply, a, b,
						c.HasRewardedUsefulWorkTask(task.ID),
					}
				}

				initial := economicSnapshot(t, api)

				writeQuantumCrashJSONV071(
					t,
					filepath.Join(dir, "crash-fixture.json"),
					quantumCrashFixtureV071{
						JobID:   job.ID,
						Proof:   proof,
						Reports: reports,
					},
				)

				if err := market.Close(); err != nil {
					t.Fatal(err)
				}

				owner, err := acquirePrismAPIRuntimeLock(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer owner.Release()

				probeQuantumStrictRuntimeLockV071(t, dir)

				if err := owner.Release(); err != nil {
					t.Fatal(err)
				}

				// Run the real settlement in another process.
				exe, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}

				ctx, cancel := context.WithTimeout(
					context.Background(), 30*time.Second,
				)
				defer cancel()

				cmd := exec.CommandContext(
					ctx, exe,
					"-test.run=^TestQuantumSettlementCrashHelperV071$",
					"-test.v",
				)

				cmd.Env = append(
					os.Environ(),
					"PRISM_TEST_QUANTUM_CRASH_DIR="+dir,
					"PRISM_TEST_QUANTUM_CRASH_STAGE="+stage,
				)

				output, err := cmd.CombinedOutput()

				var exit *exec.ExitError

				if ctx.Err() != nil ||
					!errors.As(err, &exit) ||
					exit.ExitCode() != quantumCrashExitCodeV071 {
					t.Fatalf(
						"unexpected child exit: %v\n%s",
						err, output,
					)
				}

				t.Logf("CRASH CONFIRMED: %s", stage)

				lockPath := filepath.Join(
					dir, prismAPIRuntimeLockName,
				)

				info, err := os.Lstat(lockPath)
				if err != nil || !info.IsDir() {
					t.Fatal("crashed process did not retain runtime lock")
				}

				probeQuantumStrictRuntimeLockV071(t, dir)

				// Child has exited and been waited on.
				// Clearance is limited to this temporary test directory.
				if err := os.Remove(lockPath); err != nil {
					t.Fatal(err)
				}

				recoveryLock, err :=
					acquirePrismAPIRuntimeLock(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer recoveryLock.Release()

				t.Log("PASS: exclusive recovery lock acquired")

				// Reopen persisted marketplace state.
				reopened, err :=
					compute.NewPersistentMarketplace(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()

				api.computeMarket = reopened

				stored, err := reopened.Get(job.ID)
				if err != nil {
					t.Fatal(err)
				}

				if stored.Status != compute.JobStatusClaimed ||
					stored.ProofID != "" {
					t.Fatal("marketplace unexpectedly completed")
				}

				paths, err := filepath.Glob(
					filepath.Join(dir,
						"quantum-settlement-auth-*.json"),
				)
				if err != nil || len(paths) != 1 {
					t.Fatalf("expected one authorization: %v", err)
				}

				txID := strings.TrimSuffix(
					strings.TrimPrefix(
						filepath.Base(paths[0]),
						"quantum-settlement-auth-",
					),
					".json",
				)

				// Rotate the trusted policy from epoch 7 to 8.
				rotated := policy
				rotated.RequiredApprovals = 3

				policy8 := filepath.Join(dir, "policy-8.json")

				writeQuantumCrashJSONV071(t, policy8, rotated)

				config8, err := configureQuantumStrictSettlement(
					dir, policy8, 8, "127.0.0.1",
				)
				if err != nil {
					t.Fatal(err)
				}

				restarted := &apiServer{
					dataPath:                dir,
					computeMarket:           reopened,
					quantumStrictSettlement: config8,
				}

				record, err :=
					verifyQuantumHistoricalSettlementAuthorization(
						dir, job.ID, txID, proof,
					)

				if err != nil || record.Epoch != 7 {
					t.Fatalf("historical record invalid: %v", err)
				}

				before := economicSnapshot(t, restarted)

				if stage == "after-authorization" {
					if !reflect.DeepEqual(initial, before) {
						t.Fatal("pre-payment crash changed chain")
					}

					for _, supplied := range [][]usefulwork.QuantumSettlementReport{
						nil, reports,
					} {
						if _, err := settleComputeJobWithQuantumReports(
							restarted, job.ID, proof, supplied,
						); err == nil {
							t.Fatal("orphan authorization enabled payment")
						}
					}

					after := economicSnapshot(t, restarted)

					if !reflect.DeepEqual(initial, after) {
						t.Fatal("rejected retry changed economic state")
					}

					stored, err := reopened.Get(job.ID)

					if err != nil ||
						stored.Status != compute.JobStatusClaimed ||
						stored.ProofID != "" {
						t.Fatal("rejected retry changed marketplace")
					}

					t.Log("PASS: orphan authorization cannot pay")

					oldBytes, err := os.ReadFile(paths[0])
					if err != nil {
						t.Fatal(err)
					}

					var fresh []usefulwork.QuantumSettlementReport

					for _, verifier := range verifiers {
						r, err := usefulwork.SignQuantumSettlementReport(
							proof, verifier, rotated, 8,
						)
						if err != nil {
							t.Fatal(err)
						}

						fresh = append(fresh, r)
					}

					result, err := settleComputeJobWithQuantumReports(
						restarted, job.ID, proof, fresh,
					)

					if err != nil ||
						result.Recovered ||
						result.SettlementTxID != txID ||
						result.Job.Status != compute.JobStatusVerified {
						t.Fatalf(
							"fresh settlement failed: %+v %v",
							result, err,
						)
					}

					archived, err := os.ReadFile(
						paths[0] + ".epoch-7.orphan",
					)

					if err != nil ||
						!bytes.Equal(oldBytes, archived) {
						t.Fatal("orphan archival evidence mismatch")
					}

					current, err :=
						verifyQuantumHistoricalSettlementAuthorization(
							dir, job.ID, txID, proof,
						)

					if err != nil ||
						current.Epoch != 8 ||
						len(current.Reports) != 3 {
						t.Fatal("new authorization not persisted")
					}

					c, validators, _, err := restarted.loadState()
					if err != nil {
						t.Fatal(err)
					}

					if !c.ValidateChain(validators) {
						t.Fatal("invalid chain after fresh settlement")
					}

					proofCount := 0
					bountyCount := 0

					for _, block := range c.Blocks {
						for _, p := range block.UsefulWork {
							if p.ID == proof.ID {
								proofCount++
							}
						}

						for _, tx := range block.Transactions {
							if tx.ID == txID {
								bountyCount++

								if tx.From != alice.Address ||
									tx.To != bob.Address ||
									tx.Amount != job.Reward {
									t.Fatal("invalid new bounty")
								}
							}
						}
					}

					if proofCount != 1 || bountyCount != 1 {
						t.Fatal("unexpected payment multiplicity")
					}

					committed := economicSnapshot(t, restarted)

					retry, err := settleComputeJob(
						restarted, job.ID, proof,
					)

					if err != nil ||
						!retry.Recovered ||
						retry.SettlementTxID != txID ||
						!reflect.DeepEqual(
							committed,
							economicSnapshot(t, restarted),
						) {
						t.Fatal("fresh payment recovery failed")
					}

					t.Log("PASS: epoch 8 quorum settled orphaned tx exactly once")
					return
				}

				// Verify that the exact bounty was committed.
				c, _, _, err := restarted.loadState()
				if err != nil {
					t.Fatal(err)
				}

				proofCount := 0
				bountyCount := 0
				var proofBlock uint64
				var bountyBlock uint64

				for _, block := range c.Blocks {
					for _, p := range block.UsefulWork {
						if p.ID == proof.ID {
							proofCount++
							proofBlock = block.Height
						}
					}

					for _, tx := range block.Transactions {
						if tx.ID == txID {
							bountyCount++
							bountyBlock = block.Height

							if tx.From != alice.Address ||
								tx.To != bob.Address ||
								tx.Amount != job.Reward {
								t.Fatal("invalid committed bounty")
							}
						}
					}
				}

				if proofCount != 1 ||
					bountyCount != 1 ||
					proofBlock != bountyBlock {
					t.Fatal("unexpected committed payment state")
				}

				// Recover without new verifier signatures.
				for i := 0; i < 2; i++ {
					result, err := settleComputeJob(
						restarted, job.ID, proof,
					)

					if err != nil ||
						!result.Recovered ||
						result.SettlementTxID != txID ||
						result.Job.Status != compute.JobStatusVerified {
						t.Fatalf("recovery failed: %v", err)
					}

					if !reflect.DeepEqual(
						before,
						economicSnapshot(t, restarted),
					) {
						t.Fatal("recovery changed economic state")
					}
				}

				stored, err = reopened.Get(job.ID)
				if err != nil ||
					stored.Status != compute.JobStatusVerified ||
					stored.ProofID != proof.ID {
					t.Fatal("marketplace recovery not completed")
				}

				t.Log("PASS: historical payment recovered without double pay")
			})
		}
	}
}
