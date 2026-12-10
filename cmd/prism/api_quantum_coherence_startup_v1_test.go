package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"prism/internal/compute"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQPB05C2B2ProtectedStartup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux coherence startup laboratory")
	}

	t.Setenv("PRISM_QUANTUM_BACKEND", "")

	const host = "127.0.0.1"
	const epoch uint64 = 7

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

	policyDir := t.TempDir()

	writePolicy := func(
		name string,
		p usefulwork.QuantumQuorumPolicy,
	) string {
		t.Helper()

		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}

		path := filepath.Join(policyDir, name)

		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	first := writePolicy("policy-7.json", policy)

	rotated := policy
	rotated.RequiredApprovals = 3

	second := writePolicy("policy-8.json", rotated)

	bell := policy
	bell.Model = "bell-ideal-v1"

	bellPath := writePolicy("bell.json", bell)

	newNode := func(t *testing.T) (
		string, *compute.Marketplace,
	) {
		t.Helper()

		chain, pos, wallets, err := createNode()
		if err != nil {
			t.Fatal(err)
		}

		dir := t.TempDir()

		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}

		if err := storage.Save(
			dir, chain, pos, wallets,
		); err != nil {
			t.Fatal(err)
		}

		return dir, compute.NewMarketplace()
	}

	dir, market := newNode(t)

	marker := filepath.Join(
		dir, quantumCoherenceModeFileV1,
	)

	journal := filepath.Join(
		dir, quantumStrictEpochJournalName,
	)

	start := func(
		p string,
		e uint64,
		bind string,
		enabled bool,
		init bool,
	) (*quantumStrictSettlementConfig, error) {
		return configureQuantumCoherenceStartupV1(
			dir, p, e, bind, enabled, init, market,
		)
	}

	reject := func(
		t *testing.T,
		cfg *quantumStrictSettlementConfig,
		err error,
	) {
		t.Helper()

		if err == nil || cfg != nil {
			t.Fatalf("unexpected startup: %+v %v", cfg, err)
		}

		t.Logf("REJECT: %v", err)
	}

	absent := func(t *testing.T, path string) {
		t.Helper()

		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected file: %s (%v)", path, err)
		}
	}

	read := func(t *testing.T, path string) []byte {
		t.Helper()

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		return data
	}

	t.Run("LegacyBeforeActivation", func(t *testing.T) {
		cfg, err := start("", 0, host, false, false)

		if err != nil || cfg != nil {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		absent(t, marker)
		absent(t, journal)
	})

	t.Run("InvalidInitialConfigurations", func(t *testing.T) {
		tests := []struct {
			name    string
			path    string
			epoch   uint64
			host    string
			enabled bool
			init    bool
		}{
			{"InitWithoutMode", first, epoch, host, false, true},
			{"NoImplicitInit", first, epoch, host, true, false},
			{"PublicBind", first, epoch, "0.0.0.0", true, true},
			{"MissingPolicy", "", epoch, host, true, true},
			{"ZeroEpoch", first, 0, host, true, true},
			{"BellPolicy", bellPath, epoch, host, true, true},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				cfg, err := start(
					tc.path, tc.epoch, tc.host,
					tc.enabled, tc.init,
				)

				reject(t, cfg, err)
				absent(t, marker)
				absent(t, journal)
			})
		}
	})

	t.Run("UnsafeDirectory", func(t *testing.T) {
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}()

		cfg, err := start(first, epoch, host, true, true)

		reject(t, cfg, err)
		absent(t, marker)
	})

	t.Run("ExistingMarketplace", func(t *testing.T) {
		otherDir, otherMarket := newNode(t)

		task, err := usefulwork.NewQuantumSimulationTask(
			3, 4096,
		)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := otherMarket.Create(
			task, "Alice", 31, 570001,
		); err != nil {
			t.Fatal(err)
		}

		cfg, err := configureQuantumCoherenceStartupV1(
			otherDir, first, epoch, host,
			true, true, otherMarket,
		)

		reject(t, cfg, err)

		absent(t, filepath.Join(
			otherDir, quantumCoherenceModeFileV1,
		))
	})

	t.Run("ExistingStrictHistory", func(t *testing.T) {
		otherDir, otherMarket := newNode(t)

		if _, err := configureQuantumStrictSettlement(
			otherDir, first, epoch, host,
		); err != nil {
			t.Fatal(err)
		}

		cfg, err := configureQuantumCoherenceStartupV1(
			otherDir, first, epoch, host,
			true, true, otherMarket,
		)

		reject(t, cfg, err)

		absent(t, filepath.Join(
			otherDir, quantumCoherenceModeFileV1,
		))
	})

	t.Run("InterruptedActivationFailsClosed", func(t *testing.T) {
		otherDir, otherMarket := newNode(t)

		// Simulate interruption after marker publication
		// but before creation of the trusted policy journal.
		config := &quantumStrictSettlementConfig{
			Policy:           policy,
			Epoch:            epoch,
			RequireCoherence: true,
		}

		if err := publishQuantumCoherenceModeV1(
			otherDir, config,
		); err != nil {
			t.Fatal(err)
		}

		for _, flags := range [][2]bool{
			{false, false},
			{true, false},
			{true, true},
		} {
			cfg, err := configureQuantumCoherenceStartupV1(
				otherDir, first, epoch, host,
				flags[0], flags[1], otherMarket,
			)

			reject(t, cfg, err)
		}

		absent(t, filepath.Join(
			otherDir, quantumStrictEpochJournalName,
		))

		t.Log("PASS: no implicit repair or downgrade")
	})

	t.Run("ExplicitActivation", func(t *testing.T) {
		cfg, err := start(first, epoch, host, true, true)

		if err != nil || cfg == nil ||
			!cfg.RequireCoherence ||
			cfg.Epoch != epoch {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		if err := verifyQuantumCoherenceModeV1(
			dir, cfg, true,
		); err != nil {
			t.Fatal(err)
		}

		t.Log("PASS: explicit activation")
	})

	originalMarker := read(t, marker)
	originalJournal := read(t, journal)

	t.Run("IdempotentRestart", func(t *testing.T) {
		cfg, err := start(first, epoch, host, true, false)

		if err != nil || cfg == nil ||
			!cfg.RequireCoherence {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		if !bytes.Equal(originalMarker, read(t, marker)) ||
			!bytes.Equal(originalJournal, read(t, journal)) {
			t.Fatal("restart changed activation state")
		}
	})

	t.Run("DowngradeAndReinit", func(t *testing.T) {
		cfg, err := start(first, epoch, host, false, false)
		reject(t, cfg, err)

		cfg, err = start("", 0, host, false, false)
		reject(t, cfg, err)

		cfg, err = start(first, epoch, host, true, true)
		reject(t, cfg, err)

		if !bytes.Equal(originalJournal, read(t, journal)) {
			t.Fatal("rejected startup changed journal")
		}
	})

	t.Run("ActualCLIRejectsDowngrade", func(t *testing.T) {
		// No network listener should start on this path.
		code := runAPICommand([]string{
			"-data", dir,
			"-host", host,
		})

		if code == 0 {
			t.Fatal("CLI accepted legacy downgrade")
		}

		if !bytes.Equal(originalMarker, read(t, marker)) ||
			!bytes.Equal(originalJournal, read(t, journal)) {
			t.Fatal("CLI rejection changed trust state")
		}

		t.Log("PASS: real CLI startup rejected")
	})

	t.Run("PolicyChangeWithoutEpoch", func(t *testing.T) {
		cfg, err := start(second, epoch, host, true, false)

		reject(t, cfg, err)

		if !bytes.Equal(originalJournal, read(t, journal)) {
			t.Fatal("invalid rotation modified journal")
		}
	})

	t.Run("PolicyRotation", func(t *testing.T) {
		cfg, err := start(
			second, epoch+1, host, true, false,
		)

		if err != nil || cfg == nil ||
			cfg.Epoch != epoch+1 ||
			!cfg.RequireCoherence {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}

		if !bytes.Equal(originalMarker, read(t, marker)) {
			t.Fatal("rotation changed activation floor")
		}

		cfg, err = start(first, epoch, host, true, false)
		reject(t, cfg, err)
	})

	t.Run("MissingActivationHistory", func(t *testing.T) {
		before := read(t, journal)

		defer func() {
			if err := os.WriteFile(
				journal, before, 0600,
			); err != nil {
				t.Fatal(err)
			}
		}()

		lines := bytes.Split(
			bytes.TrimSuffix(before, []byte("\n")),
			[]byte("\n"),
		)

		if len(lines) != 2 {
			t.Fatal("unexpected journal fixture")
		}

		latest := append(
			append([]byte(nil), lines[1]...),
			'\n',
		)

		if err := os.WriteFile(
			journal, latest, 0600,
		); err != nil {
			t.Fatal(err)
		}

		cfg, err := start(
			second, epoch+2, host, true, false,
		)

		reject(t, cfg, err)

		if !bytes.Equal(latest, read(t, journal)) {
			t.Fatal("rejected startup extended journal")
		}
	})

	if !bytes.Equal(originalMarker, read(t, marker)) {
		t.Fatal("activation marker changed")
	}

	t.Log("PASS: protected startup invariants")
}
