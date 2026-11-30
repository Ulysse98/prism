package main

import (
	"reflect"
	"strings"
	"testing"

	"prism/internal/compute"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
)

func TestGHZSettlementAdversarialV071(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	chain, pos, wallets, err := createNode()
	if err != nil {
		t.Fatal(err)
	}

	alice := wallets["Alice"]
	bob := wallets["Bob"]

	if alice == nil || bob == nil {
		t.Fatal("missing test wallets")
	}

	dataPath := t.TempDir()

	if err := storage.Save(
		dataPath, chain, pos, wallets,
	); err != nil {
		t.Fatal(err)
	}

	market, err := compute.NewPersistentMarketplace(
		dataPath,
	)
	if err != nil {
		t.Fatal(err)
	}

	registerComputeMarketplaceCleanup(t, market)

	task, err := usefulwork.NewQuantumSimulationTask(
		3, 4096,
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
	chainID := p2p.MakeChainID(genesis)

	proof, err := usefulwork.ExecuteCompute(
		job.Task, job.ID, chainID, genesis, bob,
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := usefulwork.VerifyProof(proof); err != nil {
		t.Fatal(err)
	}

	api := &apiServer{
		dataPath:      dataPath,
		computeMarket: market,
	}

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
			len(c.Blocks),
			tip.Height,
			tip.Hash,
			supply,
			a,
			b,
			j.Status,
			j.ProofID,
			c.HasRewardedUsefulWorkTask(task.ID),
		}
	}

	reject := func(
		t *testing.T,
		bad usefulwork.Proof,
	) {
		t.Helper()

		before := snapshot(t)

		_, err := settleComputeJob(api, job.ID, bad)
		if err == nil {
			t.Fatal("invalid settlement accepted")
		}

		after := snapshot(t)

		if !reflect.DeepEqual(before, after) {
			t.Fatalf(
				"rejected settlement mutated state\nbefore=%v\nafter=%v",
				before, after,
			)
		}

		t.Logf("REJECT: %v; state unchanged", err)
	}

	t.Run("TamperedHistogram", func(t *testing.T) {
		bad := proof
		bad.ResultValues = append(
			[]uint64(nil), proof.ResultValues...,
		)
		bad.ResultValues[0]--
		bad.ResultValues[1]++

		reject(t, bad)
	})

	t.Run("TamperedProofID", func(t *testing.T) {
		bad := proof
		bad.ID = strings.Repeat("0", 64)

		reject(t, bad)
	})

	t.Run("WrongJobContextSigned", func(t *testing.T) {
		wrongJob := strings.Repeat("a", 64)
		if wrongJob == job.ID {
			wrongJob = strings.Repeat("b", 64)
		}

		bad, err := usefulwork.ExecuteCompute(
			job.Task,
			wrongJob,
			chainID,
			genesis,
			bob,
		)
		if err != nil {
			t.Fatal(err)
		}

		if err := usefulwork.VerifyProof(bad); err != nil {
			t.Fatalf("invalid attack fixture: %v", err)
		}

		reject(t, bad)
	})

	// Ensure rejection did not prevent legitimate settlement.
	settlement, err := settleComputeJob(
		api, job.ID, proof,
	)
	if err != nil {
		t.Fatal(err)
	}

	if settlement.Job.Status != compute.JobStatusVerified {
		t.Fatal("valid job was not verified")
	}

	if settlement.SettlementTxID == "" {
		t.Fatal("missing settlement transaction")
	}

	t.Log("ACCEPT: legitimate GHZ settlement")

	t.Run("TamperedAfterSettlement", func(t *testing.T) {
		bad := proof
		bad.ResultValues = append(
			[]uint64(nil), proof.ResultValues...,
		)
		bad.ResultValues[0]--
		bad.ResultValues[1]++

		reject(t, bad)
	})

	t.Run("IdempotentReplay", func(t *testing.T) {
		before := snapshot(t)

		retry, err := settleComputeJob(
			api, job.ID, proof,
		)
		if err != nil {
			t.Fatal(err)
		}

		if !retry.Recovered {
			t.Fatal("replay must use recovery")
		}

		if retry.SettlementTxID != settlement.SettlementTxID {
			t.Fatal("replay changed settlement transaction")
		}

		if !reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("replay mutated economic state")
		}

		t.Log("RECOVERED: no duplicate payment")
	})
}
