package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQuantumStrictStartupV071(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux durable strict settlement laboratory")
	}
	dir := t.TempDir()
	const host = "127.0.0.1"

	journal := filepath.Join(
		dir, quantumStrictEpochJournalName,
	)

	policy := usefulwork.QuantumQuorumPolicy{
		Model:             "ghz-ideal-v1",
		RequiredApprovals: 2,
	}

	for i := 0; i < 3; i++ {
		w, err := wallet.New()
		if err != nil {
			t.Fatal(err)
		}

		policy.AuthorizedVerifiers = append(
			policy.AuthorizedVerifiers, w.Address,
		)
	}

	writePolicy := func(
		name string,
		p usefulwork.QuantumQuorumPolicy,
	) string {
		t.Helper()

		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}

		path := filepath.Join(dir, name)

		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	first := writePolicy("policy-7.json", policy)

	rotated := policy
	rotated.RequiredApprovals = 3

	second := writePolicy("policy-8.json", rotated)

	readJournal := func(t *testing.T) []byte {
		t.Helper()

		data, err := os.ReadFile(journal)
		if err != nil {
			t.Fatal(err)
		}

		return data
	}

	reject := func(
		t *testing.T,
		path string,
		epoch uint64,
		bind string,
	) {
		t.Helper()

		before := readJournal(t)

		cfg, err := configureQuantumStrictSettlement(
			dir, path, epoch, bind,
		)

		if err == nil || cfg != nil {
			t.Fatal("invalid strict configuration accepted")
		}

		if !bytes.Equal(before, readJournal(t)) {
			t.Fatal("rejected startup mutated journal")
		}

		t.Logf("REJECT: %v; journal unchanged", err)
	}

	t.Run("FreshLegacy", func(t *testing.T) {
		cfg, err := configureQuantumStrictSettlement(
			dir, "", 0, host,
		)

		if err != nil || cfg != nil {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		if _, err := os.Lstat(journal); !os.IsNotExist(err) {
			t.Fatal("legacy startup created strict journal")
		}
	})

	t.Run("InitialActivation", func(t *testing.T) {
		cfg, err := configureQuantumStrictSettlement(
			dir, first, 7, host,
		)

		if err != nil || cfg == nil || cfg.Epoch != 7 {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		record, exists, _, err :=
			readQuantumAuditEpochJournal(journal)

		if err != nil || !exists || record.Epoch != 7 {
			t.Fatalf("record=%+v err=%v", record, err)
		}

		expected, err :=
			usefulwork.QuantumAuditPolicyFingerprint(policy)

		if err != nil ||
			record.PolicyFingerprint != expected {
			t.Fatal("persisted fingerprint mismatch")
		}

		t.Log("PASS: epoch 7 persisted")
	})

	t.Run("IdempotentRestart", func(t *testing.T) {
		before := readJournal(t)

		cfg, err := configureQuantumStrictSettlement(
			dir, first, 7, host,
		)

		if err != nil || cfg == nil || cfg.Epoch != 7 {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		if !bytes.Equal(before, readJournal(t)) {
			t.Fatal("restart modified journal")
		}
	})

	t.Run("DisablePolicy", func(t *testing.T) {
		reject(t, "", 0, host)
	})

	t.Run("MissingPolicyWithEpoch", func(t *testing.T) {
		reject(t, "", 7, host)
	})

	t.Run("ZeroEpoch", func(t *testing.T) {
		reject(t, first, 0, host)
	})

	t.Run("NonLocalHost", func(t *testing.T) {
		reject(t, first, 7, "0.0.0.0")
	})

	t.Run("MissingPolicyFile", func(t *testing.T) {
		reject(t, filepath.Join(dir, "missing.json"), 8, host)
	})

	t.Run("PolicyChangedSameEpoch", func(t *testing.T) {
		reject(t, second, 7, host)
	})

	t.Run("AuthorizedRotation", func(t *testing.T) {
		cfg, err := configureQuantumStrictSettlement(
			dir, second, 8, host,
		)

		if err != nil || cfg == nil ||
			cfg.Epoch != 8 ||
			cfg.Policy.RequiredApprovals != 3 {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		record, exists, _, err :=
			readQuantumAuditEpochJournal(journal)

		if err != nil || !exists || record.Epoch != 8 {
			t.Fatalf("record=%+v err=%v", record, err)
		}

		t.Log("PASS: epoch 8 persisted")
	})

	t.Run("EpochRollback", func(t *testing.T) {
		reject(t, first, 7, host)
	})

	t.Run("DisableAfterRotation", func(t *testing.T) {
		reject(t, "", 0, host)
	})

	t.Run("IndependentAuditHistory", func(t *testing.T) {
		before := readJournal(t)

		if err := configureQuantumAuditEpoch(
			dir, &policy, 1,
		); err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(before, readJournal(t)) {
			t.Fatal("audit startup modified settlement journal")
		}

		auditPath := filepath.Join(
			dir, quantumAuditEpochJournalName,
		)

		record, exists, _, err :=
			readQuantumAuditEpochJournal(auditPath)

		if err != nil || !exists || record.Epoch != 1 {
			t.Fatalf("audit record=%+v err=%v", record, err)
		}
	})

	t.Run("ExistingJournalLock", func(t *testing.T) {
		lock := journal + ".lock"

		if err := os.Mkdir(lock, 0700); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(lock)

		reject(t, second, 8, host)
	})

	t.Run("CorruptJournal", func(t *testing.T) {
		if err := os.WriteFile(
			journal, []byte("truncated"), 0600,
		); err != nil {
			t.Fatal(err)
		}

		reject(t, second, 9, host)
		reject(t, "", 0, host)
	})
}
