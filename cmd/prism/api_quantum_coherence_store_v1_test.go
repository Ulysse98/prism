package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQPB05BDurableCoherenceStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux coherence store laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	dir := t.TempDir()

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

	config := quantumStrictSettlementConfig{
		Policy: policy,
		Epoch:  epoch,
	}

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

	jobID := strings.Repeat("a", 64)
	txID := strings.Repeat("b", 64)

	task, err := usefulwork.NewQuantumSimulationTask(
		3, 4096,
	)
	if err != nil {
		t.Fatal(err)
	}

	proof, err := usefulwork.ExecuteCompute(
		task,
		jobID,
		"qpb05b-chain",
		"qpb05b-genesis",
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

	signBundle := func(
		e usefulwork.GHZCoherenceEvidenceV1,
		p usefulwork.QuantumQuorumPolicy,
		ep uint64,
		wallets []*wallet.Wallet,
	) quantumCoherenceBundleV1 {
		t.Helper()

		bundle := quantumCoherenceBundleV1{
			Evidence: e,
		}

		for _, verifier := range wallets {
			auth, err :=
				usefulwork.SignGHZCoherenceAuthorizationV1(
					proof, e, verifier, p, ep,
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

	bundle := signBundle(
		evidence, policy, epoch, verifiers[:2],
	)

	path, err := quantumCoherenceAuthorizationPathV1(
		dir, txID,
	)
	if err != nil {
		t.Fatal(err)
	}

	journal := filepath.Join(
		dir, quantumStrictEpochJournalName,
	)

	mustRead := func(
		t *testing.T,
		path string,
	) []byte {
		t.Helper()

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	mustWrite := func(
		t *testing.T,
		path string,
		data []byte,
	) {
		t.Helper()

		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	persist := func(
		b quantumCoherenceBundleV1,
	) error {
		return persistQuantumCoherenceAuthorizationV1(
			dir, jobID, txID, proof, b, config,
		)
	}

	read := func() (
		quantumCoherenceAuthorizationRecordV1,
		error,
	) {
		return verifyQuantumHistoricalCoherenceV1(
			dir, jobID, txID, proof,
		)
	}

	reject := func(t *testing.T, err error) {
		t.Helper()

		if err == nil {
			t.Fatal("invalid authorization accepted")
		}

		t.Logf("REJECT: %v", err)
	}

	t.Run("MissingAuthorization", func(t *testing.T) {
		_, err := read()
		reject(t, err)
	})

	t.Run("InvalidBundleNotPublished", func(t *testing.T) {
		bad := bundle
		bad.Authorizations = bundle.Authorizations[:1]

		reject(t, persist(bad))

		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("invalid bundle created a record")
		}
	})

	t.Run("DurablePublication", func(t *testing.T) {
		if err := persist(bundle); err != nil {
			t.Fatal(err)
		}

		record, err := read()
		if err != nil {
			t.Fatal(err)
		}

		if record.JobID != jobID ||
			record.TxID != txID ||
			record.ProofID != proof.ID ||
			record.Epoch != epoch ||
			record.Evidence != evidence ||
			len(record.Authorizations) != 2 {
			t.Fatal("stored authorization mismatch")
		}

		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}

		if info.Mode().Perm() != 0600 {
			t.Fatal("incorrect authorization permissions")
		}

		t.Log("PASS: durable record authenticated")
	})

	original := mustRead(t, path)

	t.Run("ExactIdempotentPublication", func(t *testing.T) {
		if err := persist(bundle); err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(original, mustRead(t, path)) {
			t.Fatal("idempotent publication changed record")
		}
	})

	t.Run("ConflictingValidEvidence", func(t *testing.T) {
		changed := evidence
		changed.Counts[1][0] += 256
		changed.Counts[1][3] -= 256

		alternate := signBundle(
			changed, policy, epoch, verifiers[:2],
		)

		result, err :=
			usefulwork.VerifyGHZCoherenceQuorumV1(
				proof,
				changed,
				alternate.Authorizations,
				policy,
				epoch,
			)

		if err != nil || !result.Accepted {
			t.Fatal("alternate fixture must be valid")
		}

		reject(t, persist(alternate))

		if !bytes.Equal(original, mustRead(t, path)) {
			t.Fatal("conflicting record overwritten")
		}
	})

	t.Run("WrongJobID", func(t *testing.T) {
		_, err := verifyQuantumHistoricalCoherenceV1(
			dir,
			strings.Repeat("c", 64),
			txID,
			proof,
		)

		reject(t, err)
	})

	t.Run("InvalidTransactionPath", func(t *testing.T) {
		_, err := quantumCoherenceAuthorizationPathV1(
			dir, "../escape",
		)

		reject(t, err)
	})

	t.Run("LegacyPathIsSeparate", func(t *testing.T) {
		legacyPath, err := quantumAuthorizationPath(
			dir, txID,
		)
		if err != nil {
			t.Fatal(err)
		}

		if legacyPath == path {
			t.Fatal("legacy and coherence paths overlap")
		}

		if _, err := os.Lstat(legacyPath); !os.IsNotExist(err) {
			t.Fatal("coherence store modified legacy path")
		}
	})

	t.Run("CopiedToAnotherTransaction", func(t *testing.T) {
		otherTx := strings.Repeat("d", 64)

		otherPath, err :=
			quantumCoherenceAuthorizationPathV1(
				dir, otherTx,
			)
		if err != nil {
			t.Fatal(err)
		}

		mustWrite(t, otherPath, original)

		_, err = verifyQuantumHistoricalCoherenceV1(
			dir, jobID, otherTx, proof,
		)

		reject(t, err)
	})

	t.Run("CanonicalFileRejections", func(t *testing.T) {
		tests := []struct {
			name string
			data []byte
		}{
			{
				"DuplicateKey",
				bytes.Replace(
					original,
					[]byte(`"version":1`),
					[]byte(`"version":1,"version":1`),
					1,
				),
			},
			{
				"UnknownField",
				bytes.Replace(
					original,
					[]byte(`"version":1`),
					[]byte(`"version":1,"unknown":0`),
					1,
				),
			},
			{
				"WrongVersion",
				bytes.Replace(
					original,
					[]byte(`"version":1`),
					[]byte(`"version":2`),
					1,
				),
			},
			{
				"TrailingObject",
				append(
					append([]byte(nil), original...),
					[]byte("{}")...,
				),
			},
			{
				"Whitespace",
				append([]byte(" "), original...),
			},
			{
				"Truncated",
				original[:len(original)/2],
			},
			{
				"Empty",
				[]byte{},
			},
			{
				"Oversized",
				bytes.Repeat(
					[]byte("x"),
					quantumCoherenceRecordMaxBytesV1+1,
				),
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				if bytes.Equal(tc.data, original) {
					t.Fatal("mutation did not change file")
				}

				defer mustWrite(t, path, original)

				mustWrite(t, path, tc.data)

				_, err := read()
				reject(t, err)
			})
		}
	})

	t.Run("CanonicalEvidenceTampering", func(t *testing.T) {
		record, err := read()
		if err != nil {
			t.Fatal(err)
		}

		record.Evidence.Counts[1][0]++
		record.Evidence.Counts[1][3]--

		data, err := encodeQuantumCoherenceRecordV1(record)
		if err != nil {
			t.Fatal(err)
		}

		defer mustWrite(t, path, original)

		mustWrite(t, path, data)

		_, err = read()
		reject(t, err)
	})

	t.Run("CanonicalSignatureTampering", func(t *testing.T) {
		record, err := read()
		if err != nil {
			t.Fatal(err)
		}

		record.Authorizations[0].Signature = ""

		data, err := encodeQuantumCoherenceRecordV1(record)
		if err != nil {
			t.Fatal(err)
		}

		defer mustWrite(t, path, original)

		mustWrite(t, path, data)

		_, err = read()
		reject(t, err)
	})

	t.Run("UnsafePermissions", func(t *testing.T) {
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
		}()

		_, err := read()
		reject(t, err)
	})

	t.Run("SymlinkRejected", func(t *testing.T) {
		backup := path + ".backup"

		if err := os.Rename(path, backup); err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := os.Remove(path); err != nil &&
				!os.IsNotExist(err) {
				t.Fatal(err)
			}

			if err := os.Rename(backup, path); err != nil {
				t.Fatal(err)
			}
		}()

		if err := os.Symlink(backup, path); err != nil {
			t.Fatal(err)
		}

		_, err := read()
		reject(t, err)

		reject(t, persist(bundle))
	})

	t.Run("MissingPolicyHistory", func(t *testing.T) {
		backup := journal + ".backup"

		if err := os.Rename(journal, backup); err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := os.Rename(backup, journal); err != nil {
				t.Fatal(err)
			}
		}()

		_, err := read()
		reject(t, err)

		reject(t, persist(bundle))
	})

	t.Run("CorruptHistoryAfterMatchingEpoch", func(t *testing.T) {
		before := mustRead(t, journal)
		defer mustWrite(t, journal, before)

		bad := append(
			append([]byte(nil), before...),
			[]byte("corrupt\n")...,
		)

		mustWrite(t, journal, bad)

		_, err := read()
		reject(t, err)

		reject(t, persist(bundle))
	})

	t.Run("UntrustedEmbeddedPolicy", func(t *testing.T) {
		foreign := policy
		foreign.RequiredApprovals = 1

		alternate := signBundle(
			evidence, foreign, epoch, verifiers[:1],
		)

		record, err := read()
		if err != nil {
			t.Fatal(err)
		}

		record.Policy = foreign
		record.Authorizations = alternate.Authorizations

		// Internally valid, but not historically trusted.
		if err := validateQuantumCoherenceRecordV1(
			record, jobID, txID, proof,
		); err != nil {
			t.Fatal(err)
		}

		data, err := encodeQuantumCoherenceRecordV1(record)
		if err != nil {
			t.Fatal(err)
		}

		defer mustWrite(t, path, original)

		mustWrite(t, path, data)

		_, err = read()
		reject(t, err)
	})

	t.Run("HistoricalReadAfterRotation", func(t *testing.T) {
		rotated := policy
		rotated.RequiredApprovals = 3

		fp, err :=
			usefulwork.QuantumAuditPolicyFingerprint(
				rotated,
			)
		if err != nil {
			t.Fatal(err)
		}

		if err := recordQuantumPolicyEpoch(
			dir,
			quantumStrictEpochJournalName,
			epoch+1,
			fp,
		); err != nil {
			t.Fatal(err)
		}

		record, err := read()
		if err != nil {
			t.Fatal(err)
		}

		if record.Epoch != epoch {
			t.Fatal("historical record changed epoch")
		}

		// Old policy can recover historical trust,
		// but cannot publish a fresh authorization.
		reject(t, persist(bundle))

		fresh := signBundle(
			evidence, rotated, epoch+1, verifiers,
		)

		current := quantumStrictSettlementConfig{
			Policy: rotated,
			Epoch:  epoch + 1,
		}

		// A new valid epoch cannot silently overwrite
		// an existing transaction authorization.
		reject(t, persistQuantumCoherenceAuthorizationV1(
			dir, jobID, txID, proof, fresh, current,
		))

		newTx := strings.Repeat("e", 64)

		if err := persistQuantumCoherenceAuthorizationV1(
			dir, jobID, newTx, proof, fresh, current,
		); err != nil {
			t.Fatal(err)
		}

		newRecord, err :=
			verifyQuantumHistoricalCoherenceV1(
				dir, jobID, newTx, proof,
			)
		if err != nil {
			t.Fatal(err)
		}

		if newRecord.Epoch != epoch+1 {
			t.Fatal("wrong new record epoch")
		}

		t.Log("PASS: historical trust and active epoch separated")
	})

	if !bytes.Equal(original, mustRead(t, path)) {
		t.Fatal("original durable record changed")
	}

	pending, err := filepath.Glob(
		filepath.Join(
			dir, ".quantum-coherence-pending-*",
		),
	)
	if err != nil || len(pending) != 0 {
		t.Fatalf("unexpected pending files: %v %v", pending, err)
	}

	t.Log("PASS: original record preserved")
}
