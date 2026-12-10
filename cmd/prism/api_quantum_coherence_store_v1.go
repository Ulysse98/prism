package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"prism/internal/usefulwork"
)

const (
	quantumCoherenceRecordVersionV1  = 1
	quantumCoherenceRecordMaxBytesV1 = 1 << 20
)

// Experimental local authorization record.
//
// The embedded policy is not a trust anchor.
// TxID is a storage association, not a separately
// signed field of the coherence authorization.
//
// This record does not establish on-chain payment.
type quantumCoherenceAuthorizationRecordV1 struct {
	Version        uint8                                    `json:"version"`
	JobID          string                                   `json:"job_id"`
	ProofID        string                                   `json:"proof_id"`
	TxID           string                                   `json:"tx_id"`
	Epoch          uint64                                   `json:"epoch"`
	Policy         usefulwork.QuantumQuorumPolicy           `json:"policy"`
	Evidence       usefulwork.GHZCoherenceEvidenceV1        `json:"evidence"`
	Authorizations []usefulwork.GHZCoherenceAuthorizationV1 `json:"authorizations"`
}

func quantumCoherenceAuthorizationPathV1(
	dir string,
	txID string,
) (string, error) {
	if strings.TrimSpace(dir) == "" ||
		!validQuantumAuthorizationID(txID) {
		return "", fmt.Errorf(
			"invalid coherence authorization path",
		)
	}

	return filepath.Join(
		dir,
		"quantum-coherence-auth-v1-"+txID+".json",
	), nil
}

func validateQuantumCoherenceRecordV1(
	record quantumCoherenceAuthorizationRecordV1,
	jobID string,
	txID string,
	proof usefulwork.Proof,
) error {
	if record.Version != quantumCoherenceRecordVersionV1 {
		return fmt.Errorf(
			"unsupported coherence record version",
		)
	}

	if !validQuantumAuthorizationID(jobID) ||
		!validQuantumAuthorizationID(txID) ||
		!validQuantumAuthorizationID(proof.ID) {
		return fmt.Errorf(
			"invalid coherence record identifiers",
		)
	}

	if record.JobID != jobID ||
		record.ProofID != proof.ID ||
		record.TxID != txID ||
		proof.JobID != jobID {
		return fmt.Errorf(
			"coherence record context mismatch",
		)
	}

	result, err := usefulwork.VerifyGHZCoherenceQuorumV1(
		proof,
		record.Evidence,
		record.Authorizations,
		record.Policy,
		record.Epoch,
	)

	if err != nil {
		return fmt.Errorf(
			"invalid stored coherence quorum: %w", err,
		)
	}

	if !result.Accepted {
		return fmt.Errorf(
			"stored coherence quorum not accepted",
		)
	}

	return nil
}

// Canonical local file representation.
// This is not a network interoperability format.
func encodeQuantumCoherenceRecordV1(
	record quantumCoherenceAuthorizationRecordV1,
) ([]byte, error) {
	data, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}

	data = append(data, '\n')

	if len(data) > quantumCoherenceRecordMaxBytesV1 {
		return nil, fmt.Errorf(
			"coherence record too large",
		)
	}

	return data, nil
}

// Must run under the runtime/settlement locks in a
// trusted private local directory.
func readQuantumCoherenceAuthorizationV1(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
) (quantumCoherenceAuthorizationRecordV1, error) {
	var zero quantumCoherenceAuthorizationRecordV1

	path, err := quantumCoherenceAuthorizationPathV1(
		dir, txID,
	)
	if err != nil {
		return zero, err
	}

	return readQuantumCoherenceRecordAtPathV1(
		path, jobID, txID, proof,
	)
}

func readQuantumCoherenceRecordAtPathV1(
	path string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
) (quantumCoherenceAuthorizationRecordV1, error) {
	var zero quantumCoherenceAuthorizationRecordV1

	info, err := os.Lstat(path)
	if err != nil {
		return zero, err
	}

	if !info.Mode().IsRegular() ||
		info.Size() <= 0 ||
		info.Size() > quantumCoherenceRecordMaxBytesV1 ||
		info.Mode().Perm()&0077 != 0 {
		return zero, fmt.Errorf(
			"invalid coherence authorization file",
		)
	}

	file, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer file.Close()

	opened, err := file.Stat()
	if err != nil {
		return zero, err
	}

	if !opened.Mode().IsRegular() ||
		!os.SameFile(info, opened) ||
		opened.Mode().Perm()&0077 != 0 ||
		opened.Size() != info.Size() {
		return zero, fmt.Errorf(
			"coherence file identity changed",
		)
	}

	data, err := io.ReadAll(io.LimitReader(
		file, quantumCoherenceRecordMaxBytesV1+1,
	))
	if err != nil {
		return zero, err
	}

	if len(data) > quantumCoherenceRecordMaxBytesV1 ||
		int64(len(data)) != info.Size() {
		return zero, fmt.Errorf(
			"changing coherence authorization file",
		)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var record quantumCoherenceAuthorizationRecordV1

	if err := decoder.Decode(&record); err != nil {
		return zero, err
	}

	var trailing any

	if err := decoder.Decode(&trailing); err != io.EOF {
		return zero, fmt.Errorf(
			"trailing coherence authorization data",
		)
	}

	canonical, err := encodeQuantumCoherenceRecordV1(
		record,
	)
	if err != nil {
		return zero, err
	}

	// Reject duplicate keys, alternate casing, null
	// substitutions and noncanonical representations.
	if !bytes.Equal(data, canonical) {
		return zero, fmt.Errorf(
			"noncanonical coherence authorization",
		)
	}

	if txID == "" {
		txID = record.TxID
	}

	if err := validateQuantumCoherenceRecordV1(
		record, jobID, txID, proof,
	); err != nil {
		return zero, err
	}

	return record, nil
}

// Authenticate the stored policy against the complete
// locally trusted strict epoch history.
//
// Future coherence mode activation requires an
// additional durable mode-specific trust boundary.
func verifyQuantumHistoricalCoherenceV1(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
) (quantumCoherenceAuthorizationRecordV1, error) {
	var zero quantumCoherenceAuthorizationRecordV1

	record, err := readQuantumCoherenceAuthorizationV1(
		dir, jobID, txID, proof,
	)
	if err != nil {
		return zero, err
	}

	return verifyQuantumCoherenceRecordTrustV1(dir, record)
}

func verifyQuantumCoherenceRecordTrustV1(
	dir string,
	record quantumCoherenceAuthorizationRecordV1,
) (quantumCoherenceAuthorizationRecordV1, error) {
	var zero quantumCoherenceAuthorizationRecordV1

	fingerprint, err :=
		usefulwork.QuantumAuditPolicyFingerprint(
			record.Policy,
		)
	if err != nil {
		return zero, err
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

	if err != nil {
		return zero, fmt.Errorf(
			"invalid strict policy history: %w", err,
		)
	}

	if !exists || !matched {
		return zero, fmt.Errorf(
			"historical coherence policy not trusted",
		)
	}

	return record, nil
}

// Local Linux publication without overwrite.
//
// Caller must hold the exclusive runtime lock and
// settlement state lock. No payment is authorized here.
//
// Conflicting records are rejected, not superseded.
// Orphan recovery is a separate future phase.
func persistQuantumCoherenceAuthorizationV1(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
	bundle quantumCoherenceBundleV1,
	config quantumStrictSettlementConfig,
) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf(
			"coherence authorization store requires Linux",
		)
	}

	path, err := quantumCoherenceAuthorizationPathV1(
		dir, txID,
	)
	if err != nil {
		return err
	}

	if err := verifyQuantumActiveSettlementPolicy(
		dir, config,
	); err != nil {
		return err
	}

	record := quantumCoherenceAuthorizationRecordV1{
		Version:        quantumCoherenceRecordVersionV1,
		JobID:          jobID,
		ProofID:        proof.ID,
		TxID:           txID,
		Epoch:          config.Epoch,
		Policy:         config.Policy,
		Evidence:       bundle.Evidence,
		Authorizations: bundle.Authorizations,
	}

	if err := validateQuantumCoherenceRecordV1(
		record, jobID, txID, proof,
	); err != nil {
		return err
	}

	data, err := encodeQuantumCoherenceRecordV1(
		record,
	)
	if err != nil {
		return err
	}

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

	// Hard-link publication is atomic and never
	// overwrites a previously published record.
	if err := os.Link(temp.Name(), path); err != nil {
		if !os.IsExist(err) {
			return err
		}

		existing, err :=
			verifyQuantumHistoricalCoherenceV1(
				dir, jobID, txID, proof,
			)
		if err != nil {
			return err
		}

		existingBytes, err :=
			encodeQuantumCoherenceRecordV1(existing)
		if err != nil {
			return err
		}

		if !bytes.Equal(existingBytes, data) {
			return fmt.Errorf(
				"coherence authorization record conflict",
			)
		}
	}

	return syncQuantumAuthorizationDirectory(dir)
}
