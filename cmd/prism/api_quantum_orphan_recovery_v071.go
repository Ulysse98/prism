package main

import (
	"fmt"
	"os"
	"strconv"

	"prism/internal/usefulwork"
)

// Caller must hold both runtime and settlement locks,
// and establish that txID is absent from the blockchain.
//
// Historical records never authorize new payments.
func prepareQuantumSettlementAuthorization(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
	reports []usefulwork.QuantumSettlementReport,
	config quantumStrictSettlementConfig,
) error {
	if err := verifyQuantumActiveSettlementPolicy(
		dir, config,
	); err != nil {
		return err
	}

	result, err := usefulwork.VerifyQuantumSettlementQuorum(
		proof, reports, config.Policy, config.Epoch,
	)
	if err != nil {
		return err
	}
	if !result.Accepted {
		return fmt.Errorf("current quorum not accepted")
	}

	path, err := quantumAuthorizationPath(dir, txID)
	if err != nil {
		return err
	}

	_, err = os.Lstat(path)

	if os.IsNotExist(err) {
		return persistQuantumSettlementAuthorization(
			dir, jobID, txID, proof, reports, config,
		)
	}
	if err != nil {
		return err
	}

	previous, err :=
		verifyQuantumHistoricalSettlementAuthorization(
			dir, jobID, txID, proof,
		)
	if err != nil {
		return err
	}

	if previous.Epoch > config.Epoch {
		return fmt.Errorf("future authorization epoch")
	}

	if previous.Epoch == config.Epoch {
		// Both submitted and stored quorums are valid
		// under the same trusted current policy.
		return syncQuantumAuthorizationDirectory(dir)
	}

	archive := path + ".epoch-" +
		strconv.FormatUint(previous.Epoch, 10) +
		".orphan"

	// Preserve the previous record without overwriting
	// any existing archival evidence.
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

		if !archiveInfo.Mode().IsRegular() ||
			!os.SameFile(currentInfo, archiveInfo) {
			return fmt.Errorf("orphan archive conflict")
		}
	}

	if err := syncQuantumAuthorizationDirectory(dir); err != nil {
		return err
	}

	if err := os.Remove(path); err != nil {
		return err
	}

	// A crash here leaves archived evidence but no
	// usable current authorization and no payment.
	if err := syncQuantumAuthorizationDirectory(dir); err != nil {
		return err
	}

	return persistQuantumSettlementAuthorization(
		dir, jobID, txID, proof, reports, config,
	)
}
