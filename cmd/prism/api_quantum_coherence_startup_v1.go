package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"prism/internal/compute"
	"prism/internal/storage"
	"prism/internal/usefulwork"
)

// Activation is deliberately restricted to an unused
// local chain. No migration of legacy settlements.
func verifyFreshCoherenceNodeV1(
	dir string,
	market *compute.Marketplace,
) error {
	if market == nil || len(market.List()) != 0 {
		return fmt.Errorf(
			"coherence activation requires an empty marketplace",
		)
	}

	chain, pos, _, err := storage.Load(dir)
	if err != nil {
		return err
	}

	if chain == nil || pos == nil ||
		len(chain.Blocks) != 1 ||
		chain.Blocks[0].Hash == "" ||
		!chain.ValidateChain(pos) {
		return fmt.Errorf(
			"coherence activation requires a valid genesis-only chain",
		)
	}

	if len(chain.Blocks[0].UsefulWork) != 0 {
		return fmt.Errorf(
			"genesis contains useful work",
		)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		name := entry.Name()

		if name == quantumCoherenceModeFileV1 ||
			strings.HasPrefix(
				name, quantumCoherenceJobPrefixV1,
			) ||
			strings.HasPrefix(
				name, quantumStrictEpochJournalName,
			) ||
			strings.HasPrefix(
				name, "quantum-settlement-auth-",
			) ||
			strings.HasPrefix(
				name, "quantum-coherence-auth-v1-",
			) ||
			strings.HasPrefix(
				name, ".quantum-auth-pending-",
			) ||
			strings.HasPrefix(
				name, ".quantum-coherence-",
			) {
			return fmt.Errorf(
				"existing settlement history prevents activation",
			)
		}
	}

	return nil
}

// Validate the complete historical journal before
// allowing any new policy epoch to be published.
func verifyCoherenceActivationHistoryV1(
	dir string,
	mode quantumCoherenceModeRecordV1,
) error {
	matched := false

	_, exists, _, err :=
		readQuantumPolicyEpochJournalWithVisitor(
			filepath.Join(
				dir, quantumStrictEpochJournalName,
			),
			func(entry quantumAuditEpochRecord) {
				if entry.Epoch == mode.ActivationEpoch &&
					entry.PolicyFingerprint ==
						mode.PolicyFingerprint {
					matched = true
				}
			},
		)

	if err != nil {
		return err
	}

	if !exists || !matched {
		return fmt.Errorf(
			"coherence activation history missing or untrusted",
		)
	}

	return nil
}

// Must be called under the exclusive API runtime lock,
// before the HTTP listener starts.
//
// Marker-first initialization intentionally fails closed
// after interrupted activation. No automatic repair.
func configureQuantumCoherenceStartupV1(
	dir string,
	policyPath string,
	epoch uint64,
	host string,
	enabled bool,
	initialize bool,
	market *compute.Marketplace,
) (*quantumStrictSettlementConfig, error) {
	if initialize && !enabled {
		return nil, fmt.Errorf(
			"coherence initialization requires enabled mode",
		)
	}

	if !enabled {
		if err := verifyQuantumCoherenceModeV1(
			dir, nil, false,
		); err != nil {
			return nil, err
		}

		return configureQuantumStrictSettlement(
			dir, policyPath, epoch, host,
		)
	}

	if runtime.GOOS != "linux" ||
		host != "127.0.0.1" {
		return nil, fmt.Errorf(
			"coherence startup requires Linux localhost",
		)
	}

	if strings.TrimSpace(policyPath) == "" ||
		epoch == 0 {
		return nil, fmt.Errorf(
			"coherence requires strict policy and positive epoch",
		)
	}

	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf(
			"coherence requires a private node directory",
		)
	}

	policy, err := loadQuantumAuditPolicy(policyPath)
	if err != nil {
		return nil, err
	}

	if policy.Model != "ghz-ideal-v1" {
		return nil, fmt.Errorf(
			"coherence requires GHZ policy",
		)
	}

	fp, err := usefulwork.QuantumAuditPolicyFingerprint(
		policy,
	)
	if err != nil {
		return nil, err
	}

	config := &quantumStrictSettlementConfig{
		Policy:           policy,
		Epoch:            epoch,
		RequireCoherence: true,
	}

	if initialize {
		if err := verifyFreshCoherenceNodeV1(
			dir, market,
		); err != nil {
			return nil, err
		}

		// Publish the durable mode marker first.
		// A later failure must never allow legacy startup.
		if err := publishQuantumCoherenceModeV1(
			dir, config,
		); err != nil {
			return nil, err
		}
	} else {
		mode, err := readQuantumCoherenceModeV1(dir)
		if err != nil {
			return nil, err
		}

		if epoch < mode.ActivationEpoch {
			return nil, fmt.Errorf(
				"coherence activation epoch rollback",
			)
		}

		if err := verifyCoherenceActivationHistoryV1(
			dir, mode,
		); err != nil {
			return nil, err
		}
	}

	if err := recordQuantumPolicyEpoch(
		dir,
		quantumStrictEpochJournalName,
		epoch,
		fp,
	); err != nil {
		return nil, err
	}

	if err := syncQuantumAuthorizationDirectory(dir); err != nil {
		return nil, err
	}

	if err := verifyQuantumCoherenceModeV1(
		dir, config, true,
	); err != nil {
		return nil, err
	}

	return config, nil
}
