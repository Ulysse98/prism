package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"

	"prism/internal/usefulwork"
)

// Caller MUST hold the exclusive runtime lock and
// settlement state lock, and establish that the exact
// proof and transaction have not been committed.
//
// Historical signatures never authorize fresh payment.
//
// An older orphan can be renewed only by the active
// quorum, with exactly the same coherence evidence.
func prepareQuantumCoherenceAuthorizationV1(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
	bundle quantumCoherenceBundleV1,
	config quantumStrictSettlementConfig,
) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("coherence recovery requires Linux")
	}

	if !config.RequireCoherence {
		return fmt.Errorf("coherence mode required")
	}

	if err := verifyQuantumCoherenceModeV1(
		dir, &config, true,
	); err != nil {
		return err
	}

	next := quantumCoherenceAuthorizationRecordV1{
		Version:        quantumCoherenceRecordVersionV1,
		JobID:          jobID,
		ProofID:        proof.ID,
		TxID:           txID,
		Epoch:          config.Epoch,
		Policy:         config.Policy,
		Evidence:       bundle.Evidence,
		Authorizations: bundle.Authorizations,
	}

	// Authenticate the complete new record before
	// performing any filesystem mutation.
	if err := validateQuantumCoherenceRecordV1(
		next, jobID, txID, proof,
	); err != nil {
		return err
	}

	if err := ensureQuantumCoherenceJobCommitmentV1(
		dir, next, proof,
	); err != nil {
		return err
	}

	path, err := quantumCoherenceAuthorizationPathV1(
		dir, txID,
	)
	if err != nil {
		return err
	}

	_, err = os.Lstat(path)

	if os.IsNotExist(err) {
		return persistQuantumCoherenceAuthorizationV1(
			dir, jobID, txID, proof, bundle, config,
		)
	}

	if err != nil {
		return err
	}

	previous, err := verifyQuantumHistoricalCoherenceV1(
		dir, jobID, txID, proof,
	)
	if err != nil {
		return err
	}

	mode, err := readQuantumCoherenceModeV1(dir)
	if err != nil {
		return err
	}

	if previous.Epoch < mode.ActivationEpoch {
		return fmt.Errorf(
			"orphan predates coherence activation",
		)
	}

	if previous.Epoch > config.Epoch {
		return fmt.Errorf("future coherence authorization")
	}

	if previous.Evidence != bundle.Evidence {
		return fmt.Errorf(
			"orphan coherence evidence conflict",
		)
	}

	if previous.Epoch == config.Epoch {
		// Preserve the existing exact-idempotence rules.
		return persistQuantumCoherenceAuthorizationV1(
			dir, jobID, txID, proof, bundle, config,
		)
	}

	data, err := encodeQuantumCoherenceRecordV1(next)
	if err != nil {
		return err
	}

	// Prepare and synchronize the replacement before
	// touching the existing authorization.
	temp, err := os.CreateTemp(
		dir, ".quantum-coherence-pending-*",
	)
	if err != nil {
		return err
	}

	defer os.Remove(temp.Name())
	defer temp.Close()

	n, err := temp.Write(data)

	if err != nil {
		return err
	}

	if n != len(data) {
		return io.ErrShortWrite
	}

	if err := temp.Sync(); err != nil {
		return err
	}

	if err := temp.Close(); err != nil {
		return err
	}

	archive := path + ".epoch-" +
		strconv.FormatUint(previous.Epoch, 10) +
		".orphan"

	// Preserve immutable archival evidence.
	if err := os.Link(path, archive); err != nil {
		if !os.IsExist(err) {
			return err
		}

		currentInfo, err := os.Lstat(path)
		if err != nil {
			return err
		}

		archiveInfo, err := os.Lstat(archive)
		if err != nil {
			return err
		}

		if !currentInfo.Mode().IsRegular() ||
			!archiveInfo.Mode().IsRegular() ||
			!os.SameFile(currentInfo, archiveInfo) {
			return fmt.Errorf(
				"coherence orphan archive conflict",
			)
		}
	}

	// The old record must be durably archived before
	// replacing the active filename.
	if err := syncQuantumAuthorizationDirectory(dir); err != nil {
		return err
	}

	// Atomic replacement under exclusive ownership.
	// Unlike unlink + publish, the active record
	// never needs to disappear during renewal.
	if err := os.Rename(temp.Name(), path); err != nil {
		return err
	}

	if err := syncQuantumAuthorizationDirectory(dir); err != nil {
		return err
	}

	// Reauthenticate the published record.
	current, err := verifyQuantumHistoricalCoherenceV1(
		dir, jobID, txID, proof,
	)
	if err != nil {
		return err
	}

	if current.Epoch != config.Epoch ||
		current.Evidence != bundle.Evidence {
		return fmt.Errorf(
			"renewed coherence authorization mismatch",
		)
	}

	return nil
}
