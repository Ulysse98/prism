package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQuantumAuthorizationStoreV071(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux durable authorization laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	worker, err := wallet.New()
	if err != nil {
		t.Fatal(err)
	}

	task, err := usefulwork.NewQuantumSimulationTask(
		3, 4096,
	)
	if err != nil {
		t.Fatal(err)
	}

	jobID := strings.Repeat("a", 64)
	txID := strings.Repeat("b", 64)

	proof, err := usefulwork.ExecuteCompute(
		task, jobID, "test-chain", "test-genesis", worker,
	)
	if err != nil {
		t.Fatal(err)
	}

	config := quantumStrictSettlementConfig{
		Epoch: 7,
		Policy: usefulwork.QuantumQuorumPolicy{
			Model:             "ghz-ideal-v1",
			RequiredApprovals: 2,
		},
	}

	var verifiers []*wallet.Wallet

	for i := 0; i < 3; i++ {
		v, err := wallet.New()
		if err != nil {
			t.Fatal(err)
		}

		verifiers = append(verifiers, v)
		config.Policy.AuthorizedVerifiers = append(
			config.Policy.AuthorizedVerifiers,
			v.Address,
		)
	}

	var reports []usefulwork.QuantumSettlementReport

	for _, v := range verifiers {
		r, err := usefulwork.SignQuantumSettlementReport(
			proof, v, config.Policy, config.Epoch,
		)
		if err != nil {
			t.Fatal(err)
		}

		reports = append(reports, r)
	}

	valid := reports[:2]

	fixture := func(t *testing.T) (string, string) {
		t.Helper()

		dir := t.TempDir()

		if err := persistQuantumSettlementAuthorization(
			dir, jobID, txID, proof, valid, config,
		); err != nil {
			t.Fatal(err)
		}

		path, err := quantumAuthorizationPath(dir, txID)
		if err != nil {
			t.Fatal(err)
		}

		return dir, path
	}

	read := func(t *testing.T, path string) []byte {
		t.Helper()

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		return data
	}

	t.Run("HistoricalTrust", func(t *testing.T) {
		appendPolicy := func(
			t *testing.T,
			dir string,
			epoch uint64,
			policy usefulwork.QuantumQuorumPolicy,
		) {
			t.Helper()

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
		}

		accept := func(t *testing.T, dir string) {
			t.Helper()

			record, err :=
				verifyQuantumHistoricalSettlementAuthorization(
					dir, jobID, txID, proof,
				)

			if err != nil || record.Epoch != config.Epoch {
				t.Fatalf(
					"historical authorization rejected: %v", err,
				)
			}

			t.Logf("ACCEPT: trusted historical epoch %d",
				record.Epoch)
		}

		reject := func(t *testing.T, dir string) {
			t.Helper()

			_, err :=
				verifyQuantumHistoricalSettlementAuthorization(
					dir, jobID, txID, proof,
				)

			if err == nil {
				t.Fatal("untrusted historical authorization accepted")
			}

			t.Logf("REJECT: %v", err)
		}

		t.Run("TrustedEpoch", func(t *testing.T) {
			dir, _ := fixture(t)

			appendPolicy(
				t, dir, config.Epoch, config.Policy,
			)

			accept(t, dir)
		})

		t.Run("HistoricalAfterRotation", func(t *testing.T) {
			dir, _ := fixture(t)

			appendPolicy(
				t, dir, config.Epoch, config.Policy,
			)

			rotated := config.Policy
			rotated.RequiredApprovals = 3

			appendPolicy(
				t, dir, config.Epoch+1, rotated,
			)

			accept(t, dir)
		})

		t.Run("MissingHistory", func(t *testing.T) {
			dir, _ := fixture(t)
			reject(t, dir)
		})

		t.Run("UntrustedEmbeddedPolicy", func(t *testing.T) {
			dir, _ := fixture(t)

			// The record has a cryptographically valid
			// 2-of-3 quorum, but the trusted policy
			// requires all three verifiers.
			trusted := config.Policy
			trusted.RequiredApprovals = 3

			appendPolicy(
				t, dir, config.Epoch, trusted,
			)

			// Prove the stored record is internally valid.
			if _, err := readQuantumSettlementAuthorization(
				dir, jobID, txID, proof,
			); err != nil {
				t.Fatalf("invalid attack fixture: %v", err)
			}

			reject(t, dir)
		})

		t.Run("UnrecordedEpoch", func(t *testing.T) {
			dir, _ := fixture(t)

			appendPolicy(
				t, dir, config.Epoch-1, config.Policy,
			)

			appendPolicy(
				t, dir, config.Epoch+1, config.Policy,
			)

			reject(t, dir)
		})

		t.Run("CorruptedTail", func(t *testing.T) {
			dir, _ := fixture(t)

			appendPolicy(
				t, dir, config.Epoch, config.Policy,
			)

			journal := filepath.Join(
				dir, quantumStrictEpochJournalName,
			)

			f, err := os.OpenFile(
				journal, os.O_WRONLY|os.O_APPEND, 0600,
			)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := f.WriteString("invalid\\n"); err != nil {
				f.Close()
				t.Fatal(err)
			}

			if err := f.Close(); err != nil {
				t.Fatal(err)
			}

			// Finding a valid entry early in the
			// journal must not hide subsequent corruption.
			reject(t, dir)
		})

		t.Run("AuditHistoryIsNotSettlementTrust", func(t *testing.T) {
			dir, _ := fixture(t)

			fingerprint, err :=
				usefulwork.QuantumAuditPolicyFingerprint(
					config.Policy,
				)
			if err != nil {
				t.Fatal(err)
			}

			if err := recordQuantumAuditPolicyEpoch(
				dir, config.Epoch, fingerprint,
			); err != nil {
				t.Fatal(err)
			}

			reject(t, dir)
		})
	})

	t.Run("PersistAndReload", func(t *testing.T) {
		dir, _ := fixture(t)

		record, err := readQuantumSettlementAuthorization(
			dir, jobID, txID, proof,
		)
		if err != nil {
			t.Fatal(err)
		}

		if record.Epoch != config.Epoch ||
			!reflect.DeepEqual(record.Policy, config.Policy) ||
			!reflect.DeepEqual(record.Reports, valid) {
			t.Fatal("durable record mismatch")
		}

		t.Log("PASS: authorization persisted and verified")
	})

	t.Run("IdempotentWrite", func(t *testing.T) {
		dir, path := fixture(t)
		before := read(t, path)

		if err := persistQuantumSettlementAuthorization(
			dir, jobID, txID, proof, valid, config,
		); err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(before, read(t, path)) {
			t.Fatal("idempotent write changed record")
		}
	})

	t.Run("ConflictingQuorum", func(t *testing.T) {
		dir, path := fixture(t)
		before := read(t, path)

		// Another valid quorum must not overwrite
		// the authorization already published for this tx.
		err := persistQuantumSettlementAuthorization(
			dir, jobID, txID, proof, reports[1:], config,
		)

		if err == nil {
			t.Fatal("conflicting record accepted")
		}

		if !bytes.Equal(before, read(t, path)) {
			t.Fatal("existing authorization overwritten")
		}

		t.Logf("REJECT: %v; record unchanged", err)
	})

	t.Run("MissingQuorum", func(t *testing.T) {
		dir := t.TempDir()

		err := persistQuantumSettlementAuthorization(
			dir, jobID, txID, proof, nil, config,
		)

		if err == nil {
			t.Fatal("unsigned record persisted")
		}

		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Fatal("rejected write mutated store")
		}
	})

	t.Run("CrossTransactionReplay", func(t *testing.T) {
		dir, path := fixture(t)

		otherTx := strings.Repeat("c", 64)

		target, err := quantumAuthorizationPath(dir, otherTx)
		if err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(
			target, read(t, path), 0600,
		); err != nil {
			t.Fatal(err)
		}

		_, err = readQuantumSettlementAuthorization(
			dir, jobID, otherTx, proof,
		)

		if err == nil {
			t.Fatal("copied authorization accepted")
		}
	})

	t.Run("CrossJobReplay", func(t *testing.T) {
		dir, _ := fixture(t)

		_, err := readQuantumSettlementAuthorization(
			dir,
			strings.Repeat("d", 64),
			txID,
			proof,
		)

		if err == nil {
			t.Fatal("foreign job authorization accepted")
		}
	})

	t.Run("TamperedSignature", func(t *testing.T) {
		dir, path := fixture(t)

		var record quantumSettlementAuthorizationRecord

		if err := json.Unmarshal(
			read(t, path), &record,
		); err != nil {
			t.Fatal(err)
		}

		record.Reports[0].Signature = "00"

		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}

		_, err = readQuantumSettlementAuthorization(
			dir, jobID, txID, proof,
		)

		if err == nil {
			t.Fatal("tampered signature accepted")
		}
	})

	t.Run("CorruptedRecord", func(t *testing.T) {
		dir, path := fixture(t)

		if err := os.WriteFile(
			path, []byte(`{"version":`), 0600,
		); err != nil {
			t.Fatal(err)
		}

		_, err := readQuantumSettlementAuthorization(
			dir, jobID, txID, proof,
		)

		if err == nil {
			t.Fatal("corrupted record accepted")
		}
	})

	t.Run("TrailingJSON", func(t *testing.T) {
		dir, path := fixture(t)

		data := append(read(t, path), []byte("{}")...)

		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}

		_, err := readQuantumSettlementAuthorization(
			dir, jobID, txID, proof,
		)

		if err == nil {
			t.Fatal("trailing JSON accepted")
		}
	})

	t.Run("SymlinkRejected", func(t *testing.T) {
		dir, path := fixture(t)

		target := path + ".original"

		if err := os.Rename(path, target); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}

		_, err := readQuantumSettlementAuthorization(
			dir, jobID, txID, proof,
		)

		if err == nil {
			t.Fatal("symlink authorization accepted")
		}
	})

	t.Run("InvalidPath", func(t *testing.T) {
		_, err := quantumAuthorizationPath(
			t.TempDir(), "../invalid",
		)

		if err == nil {
			t.Fatal("invalid identifier accepted")
		}
	})
}
