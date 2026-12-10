package main

import (
	"testing"

	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQPB05ACoherenceGate(t *testing.T) {
	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	worker, err := wallet.New()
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

	api := &apiServer{
		quantumStrictSettlement: &quantumStrictSettlementConfig{
			Policy: policy,
			Epoch:  epoch,
		},
	}

	task, err := usefulwork.NewQuantumSimulationTask(
		3, 4096,
	)
	if err != nil {
		t.Fatal(err)
	}

	proof, err := usefulwork.ExecuteCompute(
		task,
		"qpb05a-job",
		"qpb05a-chain",
		"qpb05a-genesis",
		worker,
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

	var auths []usefulwork.GHZCoherenceAuthorizationV1
	var reports []usefulwork.QuantumSettlementReport

	for i := 0; i < 2; i++ {
		auth, err :=
			usefulwork.SignGHZCoherenceAuthorizationV1(
				proof, evidence, verifiers[i],
				policy, epoch,
			)
		if err != nil {
			t.Fatal(err)
		}

		auths = append(auths, auth)
		reports = append(reports, auth.Settlement)
	}

	valid := quantumCoherenceBundleV1{
		Evidence:       evidence,
		Authorizations: auths,
	}

	accept := func(t *testing.T, err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		t.Log("ACCEPT: validation gate only")
	}

	reject := func(t *testing.T, err error) {
		t.Helper()

		if err == nil {
			t.Fatal("invalid gate request accepted")
		}

		t.Logf("REJECT: %v", err)
	}

	t.Run("CoherenceValid", func(t *testing.T) {
		accept(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &valid, true,
		))
	})

	t.Run("LegacyStrictCompatibility", func(t *testing.T) {
		accept(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, reports, nil, false,
		))
	})

	t.Run("LegacyDowngrade", func(t *testing.T) {
		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, reports, nil, true,
		))
	})

	t.Run("MissingBundle", func(t *testing.T) {
		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, nil, true,
		))
	})

	t.Run("EmptyBundle", func(t *testing.T) {
		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil,
			&quantumCoherenceBundleV1{}, true,
		))
	})

	t.Run("MixedAuthorizationFormats", func(t *testing.T) {
		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, reports, &valid, true,
		))
	})

	t.Run("CoherenceNotConfigured", func(t *testing.T) {
		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &valid, false,
		))
	})

	t.Run("MissingStrictConfiguration", func(t *testing.T) {
		legacy := &apiServer{}

		reject(t, legacy.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &valid, true,
		))
	})

	t.Run("InsufficientQuorum", func(t *testing.T) {
		bad := valid
		bad.Authorizations = auths[:1]

		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &bad, true,
		))
	})

	t.Run("DuplicateVerifier", func(t *testing.T) {
		bad := valid

		bad.Authorizations =
			[]usefulwork.GHZCoherenceAuthorizationV1{
				auths[0], auths[0],
			}

		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &bad, true,
		))
	})

	t.Run("SameScoreSubstitution", func(t *testing.T) {
		bad := valid

		bad.Evidence.Counts[1][0] += 256
		bad.Evidence.Counts[1][3] -= 256

		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &bad, true,
		))
	})

	t.Run("InvalidSignature", func(t *testing.T) {
		bad := valid

		bad.Authorizations = append(
			[]usefulwork.GHZCoherenceAuthorizationV1(nil),
			auths...,
		)

		bad.Authorizations[1].Signature = ""

		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &bad, true,
		))
	})

	t.Run("TaskMismatch", func(t *testing.T) {
		other, err := usefulwork.NewQuantumSimulationTask(
			3, 2048,
		)
		if err != nil {
			t.Fatal(err)
		}

		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			other, proof, nil, &valid, true,
		))
	})

	t.Run("CrossJobReplay", func(t *testing.T) {
		other, err := usefulwork.ExecuteCompute(
			task,
			"qpb05a-other-job",
			proof.ChainID,
			proof.GenesisHash,
			worker,
		)
		if err != nil {
			t.Fatal(err)
		}

		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			task, other, nil, &valid, true,
		))
	})

	t.Run("WrongEpoch", func(t *testing.T) {
		rotated := &apiServer{
			quantumStrictSettlement: &quantumStrictSettlementConfig{
				Policy: policy,
				Epoch:  epoch + 1,
			},
		}

		reject(t, rotated.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &valid, true,
		))
	})

	t.Run("ZeroEpoch", func(t *testing.T) {
		invalid := &apiServer{
			quantumStrictSettlement: &quantumStrictSettlementConfig{
				Policy: policy,
				Epoch:  0,
			},
		}

		reject(t, invalid.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &valid, true,
		))
	})

	t.Run("WrongPolicyModel", func(t *testing.T) {
		bad := policy
		bad.Model = "bell-ideal-v1"

		invalid := &apiServer{
			quantumStrictSettlement: &quantumStrictSettlementConfig{
				Policy: bad,
				Epoch:  epoch,
			},
		}

		reject(t, invalid.verifyQuantumCoherenceSettlementGateV1(
			task, proof, nil, &valid, true,
		))
	})

	t.Run("BellRejectedInCoherenceMode", func(t *testing.T) {
		bell, err := usefulwork.NewQuantumSimulationTask(
			2, 4096,
		)
		if err != nil {
			t.Fatal(err)
		}

		p, err := usefulwork.ExecuteCompute(
			bell,
			"qpb05a-bell-job",
			proof.ChainID,
			proof.GenesisHash,
			worker,
		)
		if err != nil {
			t.Fatal(err)
		}

		reject(t, api.verifyQuantumCoherenceSettlementGateV1(
			bell, p, nil, &valid, true,
		))
	})
}
