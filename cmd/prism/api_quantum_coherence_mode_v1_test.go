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

func TestQPB05C1DurableModeFloor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux coherence mode laboratory")
	}

	dir := t.TempDir()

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

	path := filepath.Join(
		dir, quantumCoherenceModeFileV1,
	)

	journal := filepath.Join(
		dir, quantumStrictEpochJournalName,
	)

	accept := func(t *testing.T, err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		t.Log("ACCEPT")
	}

	reject := func(t *testing.T, err error) {
		t.Helper()

		if err == nil {
			t.Fatal("invalid configuration accepted")
		}

		t.Logf("REJECT: %v", err)
	}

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

		if err := os.WriteFile(
			path, data, 0600,
		); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("LegacyBeforeActivation", func(t *testing.T) {
		accept(t, verifyQuantumCoherenceModeV1(
			dir, nil, false,
		))
	})

	t.Run("NoImplicitActivation", func(t *testing.T) {
		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))

		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("verification implicitly created marker")
		}
	})

	t.Run("MissingStrictConfiguration", func(t *testing.T) {
		reject(t, initializeQuantumCoherenceModeV1(
			dir, nil,
		))
	})

	t.Run("WrongModel", func(t *testing.T) {
		bad := config
		bad.Policy.Model = "bell-ideal-v1"

		reject(t, initializeQuantumCoherenceModeV1(
			dir, &bad,
		))
	})

	t.Run("ExplicitActivation", func(t *testing.T) {
		accept(t, initializeQuantumCoherenceModeV1(
			dir, &config,
		))

		record, err := readQuantumCoherenceModeV1(dir)
		if err != nil {
			t.Fatal(err)
		}

		if record.ActivationEpoch != epoch ||
			record.PolicyFingerprint != fingerprint {
			t.Fatal("activation marker mismatch")
		}

		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}

		if info.Mode().Perm() != 0600 {
			t.Fatal("incorrect marker permissions")
		}
	})

	original := mustRead(t, path)

	t.Run("ValidRestart", func(t *testing.T) {
		accept(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))
	})

	t.Run("LegacyDowngrade", func(t *testing.T) {
		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, false,
		))

		reject(t, verifyQuantumCoherenceModeV1(
			dir, nil, false,
		))
	})

	t.Run("ReinitializationForbidden", func(t *testing.T) {
		reject(t, initializeQuantumCoherenceModeV1(
			dir, &config,
		))

		if !bytes.Equal(original, mustRead(t, path)) {
			t.Fatal("activation marker overwritten")
		}
	})

	t.Run("MissingMarker", func(t *testing.T) {
		backup := path + ".backup"

		if err := os.Rename(path, backup); err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := os.Rename(backup, path); err != nil {
				t.Fatal(err)
			}
		}()

		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))
	})

	t.Run("MalformedMarker", func(t *testing.T) {
		tests := []struct {
			name string
			data []byte
		}{
			{"Empty", nil},
			{"Corrupt", []byte("corrupt\n")},
			{"Truncated", original[:len(original)/2]},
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
				"WrongMode",
				bytes.Replace(
					original,
					[]byte("ghz-coherence-v1"),
					[]byte("legacy"),
					1,
				),
			},
			{
				"UnknownField",
				bytes.Replace(
					original,
					[]byte(`"version":1`),
					[]byte(`"version":1,"extra":0`),
					1,
				),
			},
			{
				"Oversized",
				bytes.Repeat(
					[]byte("x"),
					quantumCoherenceModeMaxBytesV1+1,
				),
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				defer mustWrite(t, path, original)

				mustWrite(t, path, tc.data)

				reject(t, verifyQuantumCoherenceModeV1(
					dir, &config, true,
				))

				// Corruption cannot enable downgrade.
				reject(t, verifyQuantumCoherenceModeV1(
					dir, nil, false,
				))

				reject(t, initializeQuantumCoherenceModeV1(
					dir, &config,
				))
			})
		}
	})

	t.Run("ForgedPolicyFingerprint", func(t *testing.T) {
		defer mustWrite(t, path, original)

		record, err := readQuantumCoherenceModeV1(dir)
		if err != nil {
			t.Fatal(err)
		}

		record.PolicyFingerprint = strings.Repeat("0", 64)

		data, err := encodeQuantumCoherenceModeV1(record)
		if err != nil {
			t.Fatal(err)
		}

		mustWrite(t, path, data)

		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))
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

		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))
	})

	t.Run("Symlink", func(t *testing.T) {
		backup := path + ".backup"

		if err := os.Rename(path, backup); err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(backup, path); err != nil {
				t.Fatal(err)
			}
		}()

		if err := os.Symlink(backup, path); err != nil {
			t.Fatal(err)
		}

		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))

		reject(t, verifyQuantumCoherenceModeV1(
			dir, nil, false,
		))
	})

	t.Run("CorruptPolicyHistory", func(t *testing.T) {
		before := mustRead(t, journal)
		defer mustWrite(t, journal, before)

		bad := append(
			append([]byte(nil), before...),
			[]byte("invalid\n")...,
		)

		mustWrite(t, journal, bad)

		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))
	})

	t.Run("PolicyRotation", func(t *testing.T) {
		rotated := config
		rotated.Epoch++
		rotated.Policy.RequiredApprovals = 3

		fp, err :=
			usefulwork.QuantumAuditPolicyFingerprint(
				rotated.Policy,
			)
		if err != nil {
			t.Fatal(err)
		}

		if err := recordQuantumPolicyEpoch(
			dir,
			quantumStrictEpochJournalName,
			rotated.Epoch,
			fp,
		); err != nil {
			t.Fatal(err)
		}

		accept(t, verifyQuantumCoherenceModeV1(
			dir, &rotated, true,
		))

		reject(t, verifyQuantumCoherenceModeV1(
			dir, &config, true,
		))

		reject(t, verifyQuantumCoherenceModeV1(
			dir, &rotated, false,
		))

		reject(t, initializeQuantumCoherenceModeV1(
			dir, &rotated,
		))

		if !bytes.Equal(original, mustRead(t, path)) {
			t.Fatal("rotation changed activation floor")
		}

		t.Run("ActivationHistoryRemoved", func(t *testing.T) {
			before := mustRead(t, journal)
			defer mustWrite(t, journal, before)

			lines := bytes.Split(
				bytes.TrimSuffix(before, []byte("\n")),
				[]byte("\n"),
			)

			if len(lines) != 2 {
				t.Fatal("unexpected journal fixture")
			}

			// Preserve active epoch, remove the trusted
			// activation epoch from history.
			latest := append(
				append([]byte(nil), lines[1]...),
				'\n',
			)

			mustWrite(t, journal, latest)

			if err := verifyQuantumActiveSettlementPolicy(
				dir, rotated,
			); err != nil {
				t.Fatal(err)
			}

			reject(t, verifyQuantumCoherenceModeV1(
				dir, &rotated, true,
			))
		})
	})

	if !bytes.Equal(original, mustRead(t, path)) {
		t.Fatal("original mode floor changed")
	}

	pending, err := filepath.Glob(
		filepath.Join(
			dir, ".quantum-coherence-mode-pending-*",
		),
	)

	if err != nil || len(pending) != 0 {
		t.Fatalf("unexpected pending files: %v %v", pending, err)
	}

	t.Log("PASS: durable activation floor preserved")
}
