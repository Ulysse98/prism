package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"prism/internal/usefulwork"
)

const quantumStrictEpochJournalName = "quantum-strict-settlement-epochs.jsonl"

// Must be invoked under the API runtime lock before
// serving HTTP requests.
//
// A previously initialized strict journal prevents
// accidental startup in historical settlement mode.
func configureQuantumStrictSettlement(
	dataDir string,
	policyPath string,
	epoch uint64,
	host string,
) (*quantumStrictSettlementConfig, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("missing node data directory")
	}

	path := filepath.Join(
		dataDir, quantumStrictEpochJournalName,
	)

	if policyPath == "" {
		if epoch != 0 {
			return nil, fmt.Errorf(
				"strict epoch requires configured policy",
			)
		}

		// Fail closed even if the journal is corrupt,
		// empty, a directory or a symbolic link.
		for _, candidate := range []string{
			path,
			path + ".lock",
		} {
			_, err := os.Lstat(candidate)

			if err == nil {
				return nil, fmt.Errorf(
					"strict settlement history exists; policy required",
				)
			}

			if !os.IsNotExist(err) {
				return nil, err
			}
		}

		return nil, nil
	}

	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf(
			"durable strict settlement requires Linux",
		)
	}

	if host != "127.0.0.1" {
		return nil, fmt.Errorf(
			"experimental strict settlement requires localhost",
		)
	}

	if epoch == 0 {
		return nil, fmt.Errorf(
			"strict settlement requires positive epoch",
		)
	}

	policy, err := loadQuantumAuditPolicy(policyPath)
	if err != nil {
		return nil, err
	}

	fingerprint, err :=
		usefulwork.QuantumAuditPolicyFingerprint(policy)

	if err != nil {
		return nil, err
	}

	if err := recordQuantumPolicyEpoch(
		dataDir,
		quantumStrictEpochJournalName,
		epoch,
		fingerprint,
	); err != nil {
		return nil, fmt.Errorf(
			"strict policy epoch rejected: %w", err,
		)
	}

	if err := syncQuantumAuthorizationDirectory(dataDir); err != nil {
		return nil, fmt.Errorf(
			"cannot sync strict policy directory: %w", err,
		)
	}

	return &quantumStrictSettlementConfig{
		Policy: policy,
		Epoch:  epoch,
	}, nil
}
