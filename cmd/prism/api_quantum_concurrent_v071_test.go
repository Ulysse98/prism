package main

import (
	"strings"
	"testing"

	"prism/internal/compute"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
)

func TestGHZConcurrentSettlementV071(t *testing.T) {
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

	bad := proof
	bad.ID = strings.Repeat("0", 64)

	if err := usefulwork.VerifyProof(bad); err == nil {
		t.Fatal("invalid adversarial fixture")
	}

	api := &apiServer{
		dataPath:      dataPath,
		computeMarket: market,
	}

	initialBlocks := len(chain.Blocks)

	const validWorkers = 24
	const invalidWorkers = 8
	const totalWorkers = validWorkers + invalidWorkers

	type outcome struct {
		valid     bool
		recovered bool
		txID      string
		err       error
	}

	start := make(chan struct{})
	results := make(chan outcome, totalWorkers)

	for i := 0; i < totalWorkers; i++ {
		go func(valid bool) {
			<-start

			p := proof
			if !valid {
				p = bad
			}

			s, err := settleComputeJob(
				api, job.ID, p,
			)

			results <- outcome{
				valid:     valid,
				recovered: s.Recovered,
				txID:      s.SettlementTxID,
				err:       err,
			}
		}(i < validWorkers)
	}

	close(start)

	first := 0
	recovered := 0
	rejected := 0

	var settlementID string

	for i := 0; i < totalWorkers; i++ {
		r := <-results

		if !r.valid {
			if r.err == nil {
				t.Error("invalid proof accepted")
			} else {
				rejected++
			}
			continue
		}

		if r.err != nil {
			t.Errorf("valid proof rejected: %v", r.err)
			continue
		}

		if r.txID == "" {
			t.Error("empty settlement ID")
		}

		if settlementID == "" {
			settlementID = r.txID
		}

		if r.txID != settlementID {
			t.Error("inconsistent settlement ID")
		}

		if r.recovered {
			recovered++
		} else {
			first++
		}
	}

	if first != 1 ||
		recovered != validWorkers-1 ||
		rejected != invalidWorkers {
		t.Fatalf(
			"unexpected outcomes: first=%d recovered=%d rejected=%d",
			first, recovered, rejected,
		)
	}

	finalChain, _, _, err := api.loadState()
	if err != nil {
		t.Fatal(err)
	}

	if len(finalChain.Blocks) != initialBlocks+1 {
		t.Fatal("unexpected number of settlement blocks")
	}

	proofCount := 0
	paymentCount := 0

	for _, block := range finalChain.Blocks[initialBlocks:] {
		for _, p := range block.UsefulWork {
			if p.ID == proof.ID {
				proofCount++
			}
		}

		for _, tx := range block.Transactions {
			if tx.From == alice.Address &&
				tx.To == bob.Address &&
				tx.Amount == job.Reward {
				paymentCount++
			}
		}
	}

	if proofCount != 1 || paymentCount != 1 {
		t.Fatalf(
			"duplicate or missing settlement: proofs=%d payments=%d",
			proofCount, paymentCount,
		)
	}

	stored, err := market.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}

	if stored.Status != compute.JobStatusVerified ||
		stored.ProofID != proof.ID {
		t.Fatal("invalid persistent marketplace state")
	}

	if !finalChain.HasRewardedUsefulWorkTask(task.ID) {
		t.Fatal("missing on-chain rewarded task")
	}

	t.Logf(
		"workers=%d first=%d recovered=%d rejected=%d proofs=%d payments=%d",
		totalWorkers, first, recovered,
		rejected, proofCount, paymentCount,
	)

	t.Logf("settlement=%s", settlementID)
}
