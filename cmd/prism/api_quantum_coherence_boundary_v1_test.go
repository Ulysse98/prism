package main

import (
	"os"
	"reflect"
	"runtime"
	"testing"

	"prism/internal/compute"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQPB05C2AEconomicBoundary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux coherence settlement laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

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
		3, 4096,
	)
	if err != nil {
		t.Fatal(err)
	}

	job, err := market.Create(task, "Alice", 31, 550001)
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

	const epoch uint64 = 7

	config := &quantumStrictSettlementConfig{
		Policy:           policy,
		Epoch:            epoch,
		RequireCoherence: true,
	}

	fp, err := usefulwork.QuantumAuditPolicyFingerprint(
		policy,
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := recordQuantumPolicyEpoch(
		dir,
		quantumStrictEpochJournalName,
		epoch,
		fp,
	); err != nil {
		t.Fatal(err)
	}

	if err := initializeQuantumCoherenceModeV1(
		dir, config,
	); err != nil {
		t.Fatal(err)
	}

	api := &apiServer{
		dataPath:                dir,
		computeMarket:           market,
		quantumStrictSettlement: config,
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

	signBundle := func(
		e usefulwork.GHZCoherenceEvidenceV1,
	) quantumCoherenceBundleV1 {
		t.Helper()

		bundle := quantumCoherenceBundleV1{
			Evidence: e,
		}

		for _, verifier := range verifiers[:2] {
			auth, err :=
				usefulwork.SignGHZCoherenceAuthorizationV1(
					proof, e, verifier, policy, epoch,
				)
			if err != nil {
				t.Fatal(err)
			}

			bundle.Authorizations = append(
				bundle.Authorizations, auth,
			)
		}

		return bundle
	}

	valid := signBundle(evidence)

	var legacy []usefulwork.QuantumSettlementReport

	for _, auth := range valid.Authorizations {
		legacy = append(legacy, auth.Settlement)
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

		return []any{
			len(c.Blocks),
			c.Blocks[len(c.Blocks)-1].Hash,
			supply, a, b,
			j.Status, j.ProofID,
			c.HasRewardedUsefulWorkTask(task.ID),
		}
	}

	settle := func(
		reports []usefulwork.QuantumSettlementReport,
		bundle *quantumCoherenceBundleV1,
	) (apiComputeSettlementResult, error) {
		return settleComputeJobAtCoherenceBoundaryV1(
			api, job.ID, proof, reports, bundle, nil,
		)
	}

	reject := func(
		t *testing.T,
		reports []usefulwork.QuantumSettlementReport,
		bundle *quantumCoherenceBundleV1,
	) {
		t.Helper()

		before := snapshot(t)

		if _, err := settle(reports, bundle); err == nil {
			t.Fatal("invalid economic settlement accepted")
		} else {
			t.Logf("REJECT: %v", err)
		}

		if !reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("rejected settlement mutated economic state")
		}
	}

	t.Run("LegacyEntrypointBypass", func(t *testing.T) {
		before := snapshot(t)

		if _, err := settleComputeJob(
			api, job.ID, proof,
		); err == nil {
			t.Fatal("legacy bypass accepted")
		}

		if _, err := settleComputeJobWithQuantumReports(
			api, job.ID, proof, legacy,
		); err == nil {
			t.Fatal("legacy reports bypass accepted")
		}

		if !reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("legacy bypass changed state")
		}
	})

	t.Run("MissingBundle", func(t *testing.T) {
		reject(t, nil, nil)
	})

	t.Run("LegacyReports", func(t *testing.T) {
		reject(t, legacy, nil)
	})

	t.Run("MixedFormats", func(t *testing.T) {
		reject(t, legacy, &valid)
	})

	t.Run("SameScoreSubstitution", func(t *testing.T) {
		bad := valid

		bad.Evidence.Counts[1][0] += 256
		bad.Evidence.Counts[1][3] -= 256

		reject(t, nil, &bad)
	})

	t.Run("InsufficientQuorum", func(t *testing.T) {
		bad := valid
		bad.Authorizations = valid.Authorizations[:1]

		reject(t, nil, &bad)
	})

	t.Run("DurableModeDowngrade", func(t *testing.T) {
		config.RequireCoherence = false

		defer func() {
			config.RequireCoherence = true
		}()

		reject(t, legacy, nil)
	})

	t.Run("MissingModeMarker", func(t *testing.T) {
		path, err := quantumCoherenceModePathV1(dir)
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

		reject(t, nil, &valid)
	})

	var first apiComputeSettlementResult

	t.Run("AuthorizedEconomicSettlement", func(t *testing.T) {
		before := snapshot(t)

		var err error

		first, err = settle(nil, &valid)
		if err != nil {
			t.Fatal(err)
		}

		if first.Recovered ||
			first.SettlementTxID == "" ||
			first.BountyReward != job.Reward ||
			first.Job.Status != compute.JobStatusVerified {
			t.Fatalf("unexpected settlement: %+v", first)
		}

		if reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("valid settlement did not change state")
		}

		record, err := verifyQuantumHistoricalCoherenceV1(
			dir,
			job.ID,
			first.SettlementTxID,
			proof,
		)
		if err != nil {
			t.Fatal(err)
		}

		if record.Evidence != evidence ||
			len(record.Authorizations) != 2 {
			t.Fatal("durable coherence record mismatch")
		}

		legacyPath, err := quantumAuthorizationPath(
			dir, first.SettlementTxID,
		)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
			t.Fatal("legacy authorization unexpectedly published")
		}

		t.Logf(
			"ECONOMIC PASS: bounty=%d tx=%s",
			first.BountyReward,
			first.SettlementTxID,
		)
	})

	if first.SettlementTxID == "" {
		t.Fatal("initial economic settlement failed")
	}

	t.Run("HistoricalRecoveryWithoutBundle", func(t *testing.T) {
		before := snapshot(t)

		result, err := settle(nil, nil)

		if err != nil ||
			!result.Recovered ||
			result.SettlementTxID != first.SettlementTxID {
			t.Fatalf("recovery failed: %+v %v", result, err)
		}

		if !reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("recovery mutated economic state")
		}

		t.Log("RECOVERED: no duplicate payment")
	})

	t.Run("HistoricalRecoveryWithBundle", func(t *testing.T) {
		before := snapshot(t)

		result, err := settle(nil, &valid)

		if err != nil ||
			!result.Recovered ||
			result.SettlementTxID != first.SettlementTxID {
			t.Fatalf("recovery failed: %+v %v", result, err)
		}

		if !reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("retry mutated economic state")
		}
	})

	t.Run("DifferentValidHistoricalEvidence", func(t *testing.T) {
		changed := evidence
		changed.Counts[1][0] += 256
		changed.Counts[1][3] -= 256

		alternate := signBundle(changed)

		reject(t, nil, &alternate)
	})

	t.Run("MissingDurableAuthorization", func(t *testing.T) {
		path, err := quantumCoherenceAuthorizationPathV1(
			dir, first.SettlementTxID,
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

		reject(t, nil, nil)
		reject(t, nil, &valid)
		reject(t, legacy, nil)
	})

	t.Run("ExactlyOneProofAndBounty", func(t *testing.T) {
		c, _, _, err := api.loadState()
		if err != nil {
			t.Fatal(err)
		}

		proofs := 0
		payments := 0

		for _, block := range c.Blocks {
			for _, p := range block.UsefulWork {
				if p.ID == proof.ID {
					proofs++
				}
			}

			for _, tx := range block.Transactions {
				if tx.ID != first.SettlementTxID {
					continue
				}

				payments++

				if tx.From != alice.Address ||
					tx.To != bob.Address ||
					tx.Amount != job.Reward {
					t.Fatal("unexpected bounty transaction")
				}
			}
		}

		if proofs != 1 || payments != 1 {
			t.Fatalf("proofs=%d payments=%d", proofs, payments)
		}

		t.Log("ECONOMIC INVARIANT PASS: one proof, one bounty")
	})
}
