package main

import (
	"fmt"
	"path/filepath"

	"prism/internal/usefulwork"
)

// Verifies a stored authorization against the complete
// locally trusted strict settlement epoch history.
//
// This does not establish that a transaction was committed.
// The settlement caller must independently verify the
// exact on-chain proof and bounty transaction.
func verifyQuantumHistoricalSettlementAuthorization(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
) (quantumSettlementAuthorizationRecord, error) {
	var empty quantumSettlementAuthorizationRecord

	record, err := readQuantumSettlementAuthorization(
		dir, jobID, txID, proof,
	)
	if err != nil {
		return empty, fmt.Errorf(
			"invalid historical authorization: %w", err,
		)
	}

	fingerprint, err :=
		usefulwork.QuantumAuditPolicyFingerprint(
			record.Policy,
		)
	if err != nil {
		return empty, err
	}

	journal := filepath.Join(
		dir, quantumStrictEpochJournalName,
	)

	matched := false

	_, exists, _, err :=
		readQuantumPolicyEpochJournalWithVisitor(
			journal,
			func(entry quantumAuditEpochRecord) {
				if entry.Epoch == record.Epoch &&
					entry.PolicyFingerprint == fingerprint {
					matched = true
				}
			},
		)

	// The entire journal must be valid, even when
	// a matching historical record has already been found.
	if err != nil {
		return empty, fmt.Errorf(
			"invalid strict policy history: %w", err,
		)
	}

	if !exists {
		return empty, fmt.Errorf(
			"strict policy history missing",
		)
	}

	if !matched {
		return empty, fmt.Errorf(
			"historical authorization policy not trusted",
		)
	}

	return record, nil
}

func verifyQuantumActiveSettlementPolicy(
	dir string,
	config quantumStrictSettlementConfig,
) error {
	fingerprint, err :=
		usefulwork.QuantumAuditPolicyFingerprint(config.Policy)
	if err != nil {
		return err
	}

	path := filepath.Join(dir, quantumStrictEpochJournalName)

	last, exists, _, err :=
		readQuantumAuditEpochJournal(path)
	if err != nil {
		return err
	}

	if !exists ||
		last.Epoch != config.Epoch ||
		last.PolicyFingerprint != fingerprint {
		return fmt.Errorf(
			"active strict settlement policy does not match trusted history",
		)
	}

	return nil
}
