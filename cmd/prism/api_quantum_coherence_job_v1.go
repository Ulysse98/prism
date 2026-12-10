package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"prism/internal/usefulwork"
)

const quantumCoherenceJobPrefixV1 = "quantum-coherence-job-v1-"

func quantumCoherenceJobPathV1(
	dir string,
	jobID string,
) (string, error) {
	if strings.TrimSpace(dir) == "" ||
		!validQuantumAuthorizationID(jobID) {
		return "", fmt.Errorf(
			"invalid coherence job commitment path",
		)
	}

	return filepath.Join(
		dir,
		quantumCoherenceJobPrefixV1+jobID+".json",
	), nil
}

// The immutable job commitment preserves the first
// authenticated quorum, independently of payment nonce.
//
// The record's original TxID is contextual metadata,
// not the identity of this commitment.
func verifyQuantumCoherenceJobCommitmentV1(
	dir string,
	jobID string,
	proof usefulwork.Proof,
) (quantumCoherenceAuthorizationRecordV1, error) {
	var zero quantumCoherenceAuthorizationRecordV1

	path, err := quantumCoherenceJobPathV1(dir, jobID)
	if err != nil {
		return zero, err
	}

	record, err := readQuantumCoherenceRecordAtPathV1(
		path, jobID, "", proof,
	)
	if err != nil {
		return zero, err
	}

	record, err = verifyQuantumCoherenceRecordTrustV1(
		dir, record,
	)
	if err != nil {
		return zero, err
	}

	mode, err := readQuantumCoherenceModeV1(dir)
	if err != nil {
		return zero, err
	}

	if record.Epoch < mode.ActivationEpoch {
		return zero, fmt.Errorf(
			"job commitment predates coherence activation",
		)
	}

	return record, nil
}

func compareQuantumCoherenceJobCommitmentV1(
	original quantumCoherenceAuthorizationRecordV1,
	next quantumCoherenceAuthorizationRecordV1,
) error {
	if original.JobID != next.JobID ||
		original.ProofID != next.ProofID ||
		original.Evidence != next.Evidence {
		return fmt.Errorf(
			"job coherence commitment conflict",
		)
	}

	if original.Epoch > next.Epoch {
		return fmt.Errorf(
			"job commitment epoch rollback",
		)
	}

	return nil
}

// Caller must hold the exclusive runtime and settlement
// locks and establish that the job has not been paid.
//
// Publish the immutable job commitment BEFORE publishing
// or renewing the transaction authorization.
func ensureQuantumCoherenceJobCommitmentV1(
	dir string,
	next quantumCoherenceAuthorizationRecordV1,
	proof usefulwork.Proof,
) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("job commitment requires Linux")
	}

	config := quantumStrictSettlementConfig{
		Policy:           next.Policy,
		Epoch:            next.Epoch,
		RequireCoherence: true,
	}

	if err := verifyQuantumCoherenceModeV1(
		dir, &config, true,
	); err != nil {
		return err
	}

	if err := validateQuantumCoherenceRecordV1(
		next, next.JobID, next.TxID, proof,
	); err != nil {
		return err
	}

	path, err := quantumCoherenceJobPathV1(
		dir, next.JobID,
	)
	if err != nil {
		return err
	}

	_, err = os.Lstat(path)

	if err == nil {
		original, err :=
			verifyQuantumCoherenceJobCommitmentV1(
				dir, next.JobID, proof,
			)
		if err != nil {
			return err
		}

		if err := compareQuantumCoherenceJobCommitmentV1(
			original, next,
		); err != nil {
			return err
		}

		return syncQuantumAuthorizationDirectory(dir)
	}

	if !os.IsNotExist(err) {
		return err
	}

	// Do not reconstruct a missing commitment from an
	// already published authorization for this TxID.
	txPath, err := quantumCoherenceAuthorizationPathV1(
		dir, next.TxID,
	)
	if err != nil {
		return err
	}

	if _, err := os.Lstat(txPath); err == nil {
		return fmt.Errorf(
			"missing job commitment for existing authorization",
		)
	} else if !os.IsNotExist(err) {
		return err
	}

	data, err := encodeQuantumCoherenceRecordV1(next)
	if err != nil {
		return err
	}

	temp, err := os.CreateTemp(
		dir, ".quantum-coherence-job-pending-*",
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

	// Atomic publication without overwrite.
	if err := os.Link(temp.Name(), path); err != nil {
		return err
	}

	if err := syncQuantumAuthorizationDirectory(dir); err != nil {
		return err
	}

	original, err :=
		verifyQuantumCoherenceJobCommitmentV1(
			dir, next.JobID, proof,
		)
	if err != nil {
		return err
	}

	return compareQuantumCoherenceJobCommitmentV1(
		original, next,
	)
}
