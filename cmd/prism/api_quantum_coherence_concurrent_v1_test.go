package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"prism/internal/compute"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQPB06CConcurrentSettlement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux concurrent settlement laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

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

	policyPath := filepath.Join(dir, "policy-7.json")

	writeQuantumCrashJSONV071(t, policyPath, policy)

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

	job, err := market.Create(task, "Alice", 31, 590001)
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

	// Different histogram, same parity and Mermin score.
	evidenceB.Counts[1][0] += 256
	evidenceB.Counts[1][3] -= 256

	sign := func(
		e usefulwork.GHZCoherenceEvidenceV1,
	) []usefulwork.GHZCoherenceAuthorizationV1 {
		t.Helper()

		var auths []usefulwork.GHZCoherenceAuthorizationV1

		for _, verifier := range verifiers[:2] {
			auth, err :=
				usefulwork.SignGHZCoherenceAuthorizationV1(
					proof, e, verifier, policy, epoch,
				)
			if err != nil {
				t.Fatal(err)
			}

			auths = append(auths, auth)
		}

		result, err := usefulwork.VerifyGHZCoherenceQuorumV1(
			proof, e, auths, policy, epoch,
		)
		if err != nil || !result.Accepted {
			t.Fatalf("invalid fixture: %+v %v", result, err)
		}

		return auths
	}

	authsA := sign(evidenceA)
	authsB := sign(evidenceB)

	digestA, err := evidenceA.Digest()
	if err != nil {
		t.Fatal(err)
	}

	digestB, err := evidenceB.Digest()
	if err != nil {
		t.Fatal(err)
	}

	if digestA == digestB {
		t.Fatal("fixtures must commit different evidence")
	}

	api := &apiServer{
		dataPath:                dir,
		computeMarket:           market,
		quantumStrictSettlement: config,
	}

	initialBlocks := len(chain.Blocks)

	// A temporary loopback HTTP server.
	// No external network or real funds.
	server := httptest.NewServer(
		http.HandlerFunc(api.handleComputeJobAction),
	)
	defer server.Close()

	client := server.Client()
	client.Timeout = 15 * time.Second

	url := server.URL +
		"/api/v1/compute/jobs/" + job.ID + "/complete"

	marshal := func(value any) []byte {
		t.Helper()

		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}

		return data
	}

	wire := func(
		e usefulwork.GHZCoherenceEvidenceV1,
		auths []usefulwork.GHZCoherenceAuthorizationV1,
	) []byte {
		return marshal(map[string]any{
			"proof": proof,
			"quantumCoherence": map[string]any{
				"evidence": map[string]any{
					"shots":  e.Shots,
					"counts": e.Counts,
				},
				"authorizations": auths,
			},
		})
	}

	badSignature := append(
		[]usefulwork.GHZCoherenceAuthorizationV1(nil),
		authsA...,
	)

	badSignature[1].Signature = ""

	duplicate := []usefulwork.GHZCoherenceAuthorizationV1{
		authsA[0], authsA[0],
	}

	legacy := []usefulwork.QuantumSettlementReport{
		authsA[0].Settlement,
		authsA[1].Settlement,
	}

	type requestCase struct {
		group string
		body  []byte
	}

	var requests []requestCase

	add := func(group string, body []byte, count int) {
		for i := 0; i < count; i++ {
			requests = append(requests, requestCase{
				group: group,
				body:  body,
			})
		}
	}

	add("A", wire(evidenceA, authsA), 8)
	add("B", wire(evidenceB, authsB), 8)

	add("InvalidSignature",
		wire(evidenceA, badSignature), 4)

	add("DuplicateVerifier",
		wire(evidenceA, duplicate), 4)

	add("LegacyDowngrade", marshal(map[string]any{
		"proof":                    proof,
		"quantumSettlementReports": legacy,
	}), 4)

	type settlementResponse struct {
		SettlementTxID string `json:"settlementTxId"`
		BountyReward   uint64 `json:"bountyReward"`
		Recovered      bool   `json:"recovered"`
	}

	type requestResult struct {
		group  string
		status int
		raw    []byte
		value  settlementResponse
		err    error
	}

	send := func(req requestCase) requestResult {
		result := requestResult{
			group: req.group,
		}

		response, err := client.Post(
			url,
			"application/json",
			bytes.NewReader(req.body),
		)

		if err != nil {
			result.err = err
			return result
		}

		defer response.Body.Close()

		result.status = response.StatusCode

		result.raw, result.err = io.ReadAll(response.Body)
		if result.err != nil {
			return result
		}

		if result.status == http.StatusOK {
			result.err = json.Unmarshal(
				result.raw, &result.value,
			)
		}

		return result
	}

	start := make(chan struct{})
	results := make(chan requestResult, len(requests))

	var ready sync.WaitGroup
	var done sync.WaitGroup

	ready.Add(len(requests))
	done.Add(len(requests))

	for _, req := range requests {
		go func(req requestCase) {
			defer done.Done()

			ready.Done()
			<-start

			results <- send(req)
		}(req)
	}

	ready.Wait()
	close(start)

	done.Wait()
	close(results)

	fresh := 0
	recovered := 0
	rejected := 0

	winner := ""
	txID := ""

	acceptedByGroup := make(map[string]int)
	rejectedByGroup := make(map[string]int)

	for result := range results {
		if result.err != nil {
			t.Fatalf(
				"group=%s transport error=%v",
				result.group, result.err,
			)
		}

		switch result.status {
		case http.StatusOK:
			if result.group != "A" &&
				result.group != "B" {
				t.Fatalf(
					"adversarial request accepted: %s",
					result.group,
				)
			}

			if winner == "" {
				winner = result.group
			}

			if winner != result.group {
				t.Fatal("contradictory quorum accepted")
			}

			if result.value.SettlementTxID == "" ||
				result.value.BountyReward != job.Reward {
				t.Fatal("invalid economic response")
			}

			if txID == "" {
				txID = result.value.SettlementTxID
			}

			if txID != result.value.SettlementTxID {
				t.Fatal("different settlement transactions")
			}

			acceptedByGroup[result.group]++

			if result.value.Recovered {
				recovered++
			} else {
				fresh++
			}

		case http.StatusBadRequest:
			rejected++
			rejectedByGroup[result.group]++

			if result.group == "A" ||
				result.group == "B" {
				if !strings.Contains(
					string(result.raw),
					"historical coherence evidence conflict",
				) {
					t.Fatalf(
						"unexpected valid-quorum rejection: %s",
						result.raw,
					)
				}
			}

		default:
			t.Fatalf(
				"unexpected HTTP %d: %s",
				result.status, result.raw,
			)
		}
	}

	if fresh != 1 || recovered != 7 ||
		rejected != 20 {
		t.Fatalf(
			"fresh=%d recovered=%d rejected=%d",
			fresh, recovered, rejected,
		)
	}

	if winner == "" || acceptedByGroup[winner] != 8 {
		t.Fatal("expected exactly one winning quorum")
	}

	loser := "A"
	if winner == "A" {
		loser = "B"
	}

	if rejectedByGroup[loser] != 8 ||
		rejectedByGroup["InvalidSignature"] != 4 ||
		rejectedByGroup["DuplicateVerifier"] != 4 ||
		rejectedByGroup["LegacyDowngrade"] != 4 {
		t.Fatalf(
			"unexpected rejection distribution: %v",
			rejectedByGroup,
		)
	}

	t.Logf(
		"CONCURRENT PASS: winner=%s fresh=%d recovered=%d rejected=%d",
		winner, fresh, recovered, rejected,
	)

	expectedEvidence := evidenceA
	if winner == "B" {
		expectedEvidence = evidenceB
	}

	record, err := verifyQuantumHistoricalCoherenceV1(
		dir, job.ID, txID, proof,
	)
	if err != nil {
		t.Fatal(err)
	}

	if record.Evidence != expectedEvidence ||
		record.Epoch != epoch {
		t.Fatal("durable record does not match winner")
	}

	path, err := quantumCoherenceAuthorizationPathV1(
		dir, txID,
	)
	if err != nil {
		t.Fatal(err)
	}

	originalRecord, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	paths, err := filepath.Glob(
		filepath.Join(
			dir, "quantum-coherence-auth-v1-*.json",
		),
	)

	if err != nil || len(paths) != 1 ||
		paths[0] != path {
		t.Fatalf(
			"expected one authorization: %v %v",
			paths, err,
		)
	}

	// Verify persisted economic state, not just HTTP status.
	verifyEconomicState := func() string {
		t.Helper()

		c, validators, _, err := api.loadState()
		if err != nil {
			t.Fatal(err)
		}

		if !c.ValidateChain(validators) {
			t.Fatal("invalid persisted blockchain")
		}

		if len(c.Blocks) != initialBlocks+1 {
			t.Fatal("unexpected block count")
		}

		proofs := 0
		payments := 0

		var proofBlock uint64
		var paymentBlock uint64

		for _, block := range c.Blocks {
			for _, p := range block.UsefulWork {
				if p.JobID != job.ID {
					continue
				}

				proofs++

				if p.ID != proof.ID {
					t.Fatal("unexpected committed proof")
				}

				proofBlock = block.Height
			}

			for _, tx := range block.Transactions {
				if tx.ID != txID {
					continue
				}

				payments++

				if tx.From != alice.Address ||
					tx.To != bob.Address ||
					tx.Amount != job.Reward {
					t.Fatal("unexpected bounty transfer")
				}

				paymentBlock = block.Height
			}
		}

		if proofs != 1 || payments != 1 ||
			proofBlock != paymentBlock {
			t.Fatalf(
				"proofs=%d payments=%d",
				proofs, payments,
			)
		}

		j, err := market.Get(job.ID)
		if err != nil {
			t.Fatal(err)
		}

		if j.Status != compute.JobStatusVerified ||
			j.ProofID != proof.ID {
			t.Fatal("marketplace completion mismatch")
		}

		return c.Blocks[len(c.Blocks)-1].Hash
	}

	tip := verifyEconomicState()

	// Historical retries must not require fresh signatures
	// and must never mutate the committed economic state.
	for i := 0; i < 3; i++ {
		result := send(requestCase{
			group: "HistoricalRetry",
			body: marshal(map[string]any{
				"proof": proof,
			}),
		})

		if result.err != nil ||
			result.status != http.StatusOK ||
			!result.value.Recovered ||
			result.value.SettlementTxID != txID {
			t.Fatalf(
				"historical retry failed: %+v",
				result,
			)
		}
	}

	if verifyEconomicState() != tip {
		t.Fatal("historical retry changed chain tip")
	}

	currentRecord, err := os.ReadFile(path)

	if err != nil ||
		!bytes.Equal(originalRecord, currentRecord) {
		t.Fatal("durable authorization changed")
	}

	pending, err := filepath.Glob(
		filepath.Join(dir, ".quantum-coherence-pending-*"),
	)

	if err != nil || len(pending) != 0 {
		t.Fatalf(
			"unexpected pending files: %v %v",
			pending, err,
		)
	}

	t.Logf(
		"WINNER DIGEST: %x",
		func() [32]byte {
			d, err := expectedEvidence.Digest()
			if err != nil {
				t.Fatal(err)
			}
			return d
		}(),
	)

	t.Log(fmt.Sprintf(
		"ECONOMIC INVARIANT PASS: one proof, one bounty=%d",
		job.Reward,
	))

	t.Log("PASS: durable winner preserved")
	t.Log("PASS: historical retries idempotent")
}
