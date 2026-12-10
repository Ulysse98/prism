package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"prism/internal/p2p"
	"prism/internal/storage"
	"prism/internal/usefulwork"
	"prism/internal/wallet"
)

func TestQPB07CRealCLI(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux CLI laboratory")
	}

	binary := os.Getenv("PRISM_QPB07C_BINARY")

	if binary == "" {
		t.Skip("explicit qualification binary required")
	}

	if !filepath.IsAbs(binary) {
		t.Fatal("absolute qualification binary path required")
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

	if err := storage.Save(
		dir, chain, pos, wallets,
	); err != nil {
		t.Fatal(err)
	}

	expectedChain := p2p.MakeChainID(
		chain.Blocks[0].Hash,
	)

	expectedHeight := chain.Blocks[0].Height

	policy := usefulwork.QuantumQuorumPolicy{
		Model:             "ghz-ideal-v1",
		RequiredApprovals: 2,
	}

	for i := 0; i < 3; i++ {
		v, err := wallet.New()
		if err != nil {
			t.Fatal(err)
		}

		policy.AuthorizedVerifiers = append(
			policy.AuthorizedVerifiers, v.Address,
		)
	}

	policy7 := filepath.Join(dir, "policy-7.json")

	writeQuantumCrashJSONV071(t, policy7, policy)

	rotated := policy
	rotated.RequiredApprovals = 3

	policy8 := filepath.Join(dir, "policy-8.json")

	writeQuantumCrashJSONV071(t, policy8, rotated)

	marker := filepath.Join(
		dir, quantumCoherenceModeFileV1,
	)

	journal := filepath.Join(
		dir, quantumStrictEpochJournalName,
	)

	lock := filepath.Join(
		dir, prismAPIRuntimeLockName,
	)

	read := func(path string) []byte {
		t.Helper()

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		return data
	}

	absent := func(path string) {
		t.Helper()

		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected file: %s (%v)", path, err)
		}
	}

	freePort := func() int {
		t.Helper()

		listener, err := net.Listen(
			"tcp4", "127.0.0.1:0",
		)
		if err != nil {
			t.Fatal(err)
		}

		port := listener.Addr().(*net.TCPAddr).Port

		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}

		return port
	}

	arguments := func(
		port int,
		policyPath string,
		epoch uint64,
		enabled bool,
		initialize bool,
	) []string {
		args := []string{
			"api",
			"-data", dir,
			"-host", "127.0.0.1",
			"-port", strconv.Itoa(port),
		}

		if policyPath != "" {
			args = append(
				args,
				"-quantum-strict-policy", policyPath,
				"-quantum-strict-epoch",
				strconv.FormatUint(epoch, 10),
			)
		}

		if enabled {
			args = append(args, "-quantum-coherence")
		}

		if initialize {
			args = append(args, "-quantum-coherence-init")
		}

		return args
	}

	reject := func(
		args []string,
		expected string,
	) {
		t.Helper()

		ctx, cancel := context.WithTimeout(
			context.Background(), 10*time.Second,
		)
		defer cancel()

		cmd := exec.CommandContext(
			ctx, binary, args...,
		)

		output, err := cmd.CombinedOutput()

		if ctx.Err() != nil {
			t.Fatalf("unexpected CLI timeout:\n%s", output)
		}

		exit, ok := err.(*exec.ExitError)

		if !ok || exit.ExitCode() != 1 {
			t.Fatalf(
				"expected CLI rejection: err=%v\n%s",
				err, output,
			)
		}

		if !strings.Contains(
			string(output), expected,
		) {
			t.Fatalf(
				"unexpected rejection reason:\n%s",
				output,
			)
		}

		t.Logf("CLI REJECT PASS: %s", expected)
	}

	type healthResponse struct {
		Status     string `json:"status"`
		ChainID    string `json:"chainId"`
		Height     uint64 `json:"height"`
		ChainValid bool   `json:"chainValid"`
	}

	launch := func(
		name string,
		policyPath string,
		epoch uint64,
		initialize bool,
		checkCompetitor bool,
	) {
		t.Helper()

		port := freePort()

		logPath := filepath.Join(
			dir, name+".log",
		)

		logFile, err := os.Create(logPath)
		if err != nil {
			t.Fatal(err)
		}
		defer logFile.Close()

		cmd := exec.Command(
			binary,
			arguments(
				port, policyPath, epoch,
				true, initialize,
			)...,
		)

		cmd.Stdout = logFile
		cmd.Stderr = logFile

		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}

		done := make(chan struct{})
		var waitErr error

		go func() {
			waitErr = cmd.Wait()
			close(done)
		}()

		// Emergency cleanup targets only our child.
		defer func() {
			select {
			case <-done:
			default:
				_ = cmd.Process.Kill()
				<-done
			}

			if t.Failed() {
				raw, _ := os.ReadFile(logPath)
				t.Logf("CLI output:\n%s", raw)
			}
		}()

		client := &http.Client{
			Timeout: 500 * time.Millisecond,
			Transport: &http.Transport{
				Proxy:             nil,
				DisableKeepAlives: true,
			},
		}

		url := fmt.Sprintf(
			"http://127.0.0.1:%d/api/v1/health",
			port,
		)

		deadline := time.Now().Add(10 * time.Second)

		for {
			select {
			case <-done:
				t.Fatalf(
					"CLI exited during startup: %v",
					waitErr,
				)
			default:
			}

			response, err := client.Get(url)

			if err == nil {
				var health healthResponse

				decodeErr := json.NewDecoder(
					response.Body,
				).Decode(&health)

				response.Body.Close()

				if response.StatusCode != http.StatusOK ||
					decodeErr != nil ||
					health.Status != "ok" ||
					health.ChainID != expectedChain ||
					health.Height != expectedHeight ||
					!health.ChainValid {
					t.Fatalf(
						"unexpected health: %+v %v",
						health, decodeErr,
					)
				}

				break
			}

			if time.Now().After(deadline) {
				t.Fatal("CLI health endpoint unavailable")
			}

			time.Sleep(50 * time.Millisecond)
		}

		info, err := os.Lstat(lock)

		if err != nil || !info.IsDir() {
			t.Fatal("runtime lock missing")
		}

		config := quantumStrictSettlementConfig{
			Epoch:            epoch,
			RequireCoherence: true,
			Policy:           policy,
		}

		if epoch == 8 {
			config.Policy = rotated
		}

		if err := verifyQuantumCoherenceModeV1(
			dir, &config, true,
		); err != nil {
			t.Fatal(err)
		}

		t.Logf(
			"CLI HEALTH PASS: %s epoch=%d chainValid=true",
			name, epoch,
		)

		if checkCompetitor {
			reject(
				arguments(
					freePort(), policyPath,
					epoch, true, false,
				),
				"locked or unavailable",
			)
		}

		// Ctrl+C equivalent: test graceful shutdown.
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}

		select {
		case <-done:
			if waitErr != nil {
				t.Fatalf(
					"unclean CLI shutdown: %v",
					waitErr,
				)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("graceful CLI shutdown timed out")
		}

		absent(lock)

		t.Logf("CLI SHUTDOWN PASS: %s", name)
	}

	absent(marker)
	absent(journal)

	launch(
		"initial-activation",
		policy7, 7, true, true,
	)

	originalMarker := read(marker)
	originalJournal := read(journal)

	launch(
		"same-epoch-restart",
		policy7, 7, false, false,
	)

	if !bytes.Equal(originalMarker, read(marker)) ||
		!bytes.Equal(originalJournal, read(journal)) {
		t.Fatal("same-epoch restart changed trust files")
	}

	launch(
		"rotated-epoch-restart",
		policy8, 8, false, false,
	)

	currentJournal := read(journal)

	if !bytes.Equal(originalMarker, read(marker)) {
		t.Fatal("rotation changed activation marker")
	}

	if bytes.Equal(originalJournal, currentJournal) {
		t.Fatal("rotation did not extend epoch history")
	}

	reject(
		arguments(
			freePort(), policy7,
			7, true, false,
		),
		"epoch",
	)

	absent(lock)

	reject(
		arguments(
			freePort(), "",
			0, false, false,
		),
		"coherence mode downgrade forbidden",
	)

	absent(lock)

	reject(
		arguments(
			freePort(), policy8,
			8, true, true,
		),
		"existing settlement history prevents activation",
	)

	absent(lock)

	if !bytes.Equal(originalMarker, read(marker)) ||
		!bytes.Equal(currentJournal, read(journal)) {
		t.Fatal("rejected CLI startup modified trust files")
	}

	t.Log("PASS: real CLI trust state preserved")
	t.Log("QPB07C REAL BINARY QUALIFICATION PASS")
}
