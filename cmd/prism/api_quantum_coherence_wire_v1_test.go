package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"prism/internal/compute"
	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQPB05C2B1JSONAmbiguity(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		valid bool
	}{
		{"Object", `{"proof":{}}`, true},
		{"Duplicate", `{"proof":{},"proof":{}}`, false},
		{"CaseAlias", `{"proof":{},"Proof":{}}`, false},
		{"EscapedAlias", `{"proof":{},"\u0070roof":{}}`, false},
		{"NestedDuplicate", `{"proof":{"id":1,"id":2}}`, false},
		{"ArrayDuplicate", `{"x":[{"id":1,"ID":2}]}`, false},
		{"SeparateObjects", `{"x":[{"id":1},{"id":2}]}`, true},
		{"Trailing", `{} {}`, false},
		{"NullRoot", `null`, false},
		{"ArrayRoot", `[]`, false},
		{"Malformed", `{"proof":`, false},
		{"UnicodeField", `{"prööf":{}}`, false},
		{
			"ExcessiveDepth",
			`{"x":` + strings.Repeat("[", 70) +
				"0" + strings.Repeat("]", 70) + "}",
			false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateQuantumCompletionJSONV1(
				[]byte(tc.raw),
			)

			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}

	badUTF8 := []byte{'{', '"', 0xff, '"', ':', '0', '}'}

	if err := validateQuantumCompletionJSONV1(
		badUTF8,
	); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
}

func TestQPB05C2B1HTTPSettlement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux coherence HTTP laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	chain, pos, wallets, err := createNode()
	if err != nil {
		t.Fatal(err)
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

	worker := wallets["Bob"]
	if worker == nil {
		t.Fatal("missing worker")
	}

	task, err := usefulwork.NewQuantumSimulationTask(3, 4096)
	if err != nil {
		t.Fatal(err)
	}

	job, err := market.Create(task, "Alice", 31, 560001)
	if err != nil {
		t.Fatal(err)
	}

	job, err = market.Claim(job.ID, worker.Address)
	if err != nil {
		t.Fatal(err)
	}

	genesis := chain.Blocks[0].Hash

	proof, err := usefulwork.ExecuteCompute(
		task, job.ID, p2p.MakeChainID(genesis),
		genesis, worker,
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

	config := &quantumStrictSettlementConfig{
		Policy:           policy,
		Epoch:            epoch,
		RequireCoherence: true,
	}

	fp, err := usefulwork.QuantumAuditPolicyFingerprint(policy)
	if err != nil {
		t.Fatal(err)
	}

	if err := recordQuantumPolicyEpoch(
		dir, quantumStrictEpochJournalName, epoch, fp,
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

	var auths []usefulwork.GHZCoherenceAuthorizationV1
	var legacy []usefulwork.QuantumSettlementReport

	for _, verifier := range verifiers[:2] {
		auth, err := usefulwork.SignGHZCoherenceAuthorizationV1(
			proof, evidence, verifier, policy, epoch,
		)
		if err != nil {
			t.Fatal(err)
		}

		auths = append(auths, auth)
		legacy = append(legacy, auth.Settlement)
	}

	marshal := func(t *testing.T, value any) []byte {
		t.Helper()

		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}

		return raw
	}

	wire := func(
		t *testing.T,
		counts any,
		shots any,
		authorizations any,
	) []byte {
		t.Helper()

		return marshal(t, map[string]any{
			"proof": proof,
			"quantumCoherence": map[string]any{
				"evidence": map[string]any{
					"shots":  shots,
					"counts": counts,
				},
				"authorizations": authorizations,
			},
		})
	}

	valid := wire(t, evidence.Counts, evidence.Shots, auths)

	send := func(raw []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v1/compute/jobs/"+job.ID+"/complete",
			bytes.NewReader(raw),
		)

		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()

		api.handleComputeJobAction(rec, req)

		return rec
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

		return []any{
			len(c.Blocks),
			c.Blocks[len(c.Blocks)-1].Hash,
			supply,
			j.Status,
			j.ProofID,
		}
	}

	reject := func(t *testing.T, raw []byte) {
		t.Helper()

		before := snapshot(t)

		rec := send(raw)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s",
				rec.Code, rec.Body.String())
		}

		if !reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("rejected HTTP request mutated state")
		}

		t.Logf("REJECT HTTP %d: %s",
			rec.Code, rec.Body.String())
	}

	freshCounts := func() [][]any {
		out := make([][]any, 5)

		for i, histogram := range evidence.Counts {
			for _, count := range histogram {
				out[i] = append(out[i], count)
			}
		}

		return out
	}

	t.Run("MalformedEvidenceShape", func(t *testing.T) {
		tests := []struct {
			name   string
			mutate func([][]any) [][]any
		}{
			{"ExtraBasis", func(c [][]any) [][]any {
				return append(c, c[0])
			}},
			{"MissingBasis", func(c [][]any) [][]any {
				return c[:4]
			}},
			{"ExtraCounter", func(c [][]any) [][]any {
				c[0] = append(c[0], uint64(0))
				return c
			}},
			{"MissingCounter", func(c [][]any) [][]any {
				c[1] = c[1][:7]
				return c
			}},
			{"NullCounter", func(c [][]any) [][]any {
				c[0][1] = nil
				return c
			}},
			{"NegativeCounter", func(c [][]any) [][]any {
				c[0][1] = -1
				return c
			}},
			{"FractionalCounter", func(c [][]any) [][]any {
				c[0][1] = 0.5
				return c
			}},
			{"OverflowCounter", func(c [][]any) [][]any {
				c[0][0] = json.RawMessage(
					"18446744073709551616",
				)
				return c
			}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				reject(t, wire(
					t, tc.mutate(freshCounts()),
					evidence.Shots, auths,
				))
			})
		}
	})

	t.Run("NullShots", func(t *testing.T) {
		reject(t, wire(t, evidence.Counts, nil, auths))
	})

	t.Run("WrongShots", func(t *testing.T) {
		reject(t, wire(t, evidence.Counts, 4095, auths))
	})

	t.Run("NullBundle", func(t *testing.T) {
		reject(t, marshal(t, map[string]any{
			"proof":            proof,
			"quantumCoherence": nil,
		}))
	})

	t.Run("UnknownServerPolicy", func(t *testing.T) {
		raw := append(
			append([]byte(nil), valid[:len(valid)-1]...),
			[]byte(`,"requireCoherence":false}`)...,
		)

		reject(t, raw)
	})

	t.Run("DuplicateNestedShots", func(t *testing.T) {
		raw := bytes.Replace(
			valid,
			[]byte(`"shots":4096`),
			[]byte(`"shots":4096,"Shots":4096`),
			1,
		)

		if bytes.Equal(raw, valid) {
			t.Fatal("invalid mutation fixture")
		}

		reject(t, raw)
	})

	t.Run("TrailingObject", func(t *testing.T) {
		reject(t, append(
			append([]byte(nil), valid...),
			[]byte("{}")...,
		))
	})

	t.Run("OversizedBody", func(t *testing.T) {
		raw := append(
			append([]byte(nil), valid...),
			bytes.Repeat(
				[]byte(" "),
				quantumCoherenceHTTPMaxBytesV1,
			)...,
		)

		reject(t, raw)
	})

	t.Run("LegacyDowngrade", func(t *testing.T) {
		reject(t, marshal(t, map[string]any{
			"proof":                    proof,
			"quantumSettlementReports": legacy,
		}))
	})

	t.Run("MixedFormats", func(t *testing.T) {
		raw := append(
			append([]byte(nil), valid[:len(valid)-1]...),
			[]byte(`,"quantumSettlementReports":`)...,
		)

		raw = append(raw, marshal(t, legacy)...)
		raw = append(raw, '}')

		reject(t, raw)
	})

	t.Run("SameScoreSubstitution", func(t *testing.T) {
		changed := evidence
		changed.Counts[1][0] += 256
		changed.Counts[1][3] -= 256

		reject(t, wire(t, changed.Counts, changed.Shots, auths))
	})

	t.Run("InsufficientQuorum", func(t *testing.T) {
		reject(t, wire(
			t, evidence.Counts, evidence.Shots, auths[:1],
		))
	})

	t.Run("MissingBundleBeforeSettlement", func(t *testing.T) {
		reject(t, marshal(t, map[string]any{
			"proof": proof,
		}))
	})

	pending, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, entry := range pending {
		if strings.HasPrefix(
			entry.Name(), "quantum-coherence-auth-v1-",
		) {
			t.Fatal("rejected HTTP request published authorization")
		}
	}

	type response struct {
		SettlementTxID string `json:"settlementTxId"`
		BountyReward   uint64 `json:"bountyReward"`
		Recovered      bool   `json:"recovered"`
	}

	var first response

	t.Run("ValidHTTPSettlement", func(t *testing.T) {
		rec := send(valid)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s",
				rec.Code, rec.Body.String())
		}

		if err := json.Unmarshal(
			rec.Body.Bytes(), &first,
		); err != nil {
			t.Fatal(err)
		}

		if first.SettlementTxID == "" ||
			first.BountyReward != 31 ||
			first.Recovered {
			t.Fatalf("unexpected result: %+v", first)
		}

		record, err := verifyQuantumHistoricalCoherenceV1(
			dir, job.ID, first.SettlementTxID, proof,
		)
		if err != nil {
			t.Fatal(err)
		}

		if record.Evidence != evidence {
			t.Fatal("durable evidence mismatch")
		}

		t.Logf("HTTP ECONOMIC PASS: bounty=%d",
			first.BountyReward)
	})

	if first.SettlementTxID == "" {
		t.Fatal("initial HTTP settlement failed")
	}

	t.Run("HTTPIdempotentRecovery", func(t *testing.T) {
		before := snapshot(t)

		rec := send(marshal(t, map[string]any{
			"proof": proof,
		}))

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s",
				rec.Code, rec.Body.String())
		}

		var retry response

		if err := json.Unmarshal(
			rec.Body.Bytes(), &retry,
		); err != nil {
			t.Fatal(err)
		}

		if !retry.Recovered ||
			retry.SettlementTxID != first.SettlementTxID {
			t.Fatalf("unexpected retry: %+v", retry)
		}

		if !reflect.DeepEqual(before, snapshot(t)) {
			t.Fatal("HTTP retry mutated economic state")
		}

		t.Log("HTTP RECOVERY PASS: no duplicate payment")
	})
}
