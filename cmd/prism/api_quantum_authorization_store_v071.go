package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"

	"prism/internal/usefulwork"
)

const quantumAuthorizationMaxBytes = 1 << 20

type quantumSettlementAuthorizationRecord struct {
	Version uint8                                `json:"version"`
	JobID   string                               `json:"job_id"`
	ProofID string                               `json:"proof_id"`
	TxID    string                               `json:"tx_id"`
	Epoch   uint64                               `json:"epoch"`
	Policy  usefulwork.QuantumQuorumPolicy       `json:"policy"`
	Reports []usefulwork.QuantumSettlementReport `json:"reports"`
}

func validQuantumAuthorizationID(id string) bool {
	if len(id) != 64 || strings.ToLower(id) != id {
		return false
	}

	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == 32
}

func quantumAuthorizationPath(
	dir string,
	txID string,
) (string, error) {
	if strings.TrimSpace(dir) == "" ||
		!validQuantumAuthorizationID(txID) {
		return "", fmt.Errorf("invalid authorization path")
	}

	return filepath.Join(
		dir,
		"quantum-settlement-auth-"+txID+".json",
	), nil
}

// Validates the record's internal cryptographic consistency.
// Its embedded policy is NOT an independent trust anchor.
// Recovery must separately authenticate the historical policy.
func validateQuantumAuthorizationRecord(
	record quantumSettlementAuthorizationRecord,
	jobID string,
	txID string,
	proof usefulwork.Proof,
) error {
	if record.Version != 1 {
		return fmt.Errorf("unsupported authorization version")
	}

	if !validQuantumAuthorizationID(jobID) ||
		!validQuantumAuthorizationID(txID) ||
		!validQuantumAuthorizationID(proof.ID) {
		return fmt.Errorf("invalid authorization identifiers")
	}

	if record.JobID != jobID ||
		record.ProofID != proof.ID ||
		record.TxID != txID ||
		proof.JobID != jobID {
		return fmt.Errorf("authorization context mismatch")
	}

	result, err := usefulwork.VerifyQuantumSettlementQuorum(
		proof,
		record.Reports,
		record.Policy,
		record.Epoch,
	)
	if err != nil {
		return fmt.Errorf("invalid stored quorum: %w", err)
	}

	if !result.Accepted {
		return fmt.Errorf("stored quorum not accepted")
	}

	return nil
}

func readQuantumSettlementAuthorization(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
) (quantumSettlementAuthorizationRecord, error) {
	var record quantumSettlementAuthorizationRecord

	path, err := quantumAuthorizationPath(dir, txID)
	if err != nil {
		return record, err
	}

	info, err := os.Lstat(path)
	if err != nil {
		return record, err
	}

	if !info.Mode().IsRegular() ||
		info.Size() == 0 ||
		info.Size() > quantumAuthorizationMaxBytes {
		return record, fmt.Errorf("invalid authorization file")
	}

	file, err := os.Open(path)
	if err != nil {
		return record, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(
		file, quantumAuthorizationMaxBytes+1,
	))
	if err != nil {
		return record, err
	}

	if len(data) > quantumAuthorizationMaxBytes ||
		int64(len(data)) != info.Size() {
		return record, fmt.Errorf("changing authorization file")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&record); err != nil {
		return record, err
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return record, fmt.Errorf("trailing authorization data")
	}

	if err := validateQuantumAuthorizationRecord(
		record, jobID, txID, proof,
	); err != nil {
		return record, err
	}

	return record, nil
}

func syncQuantumAuthorizationDirectory(dir string) error {
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()

	return directory.Sync()
}

// Experimental Linux local-filesystem store.
// Must be used under the server's exclusive runtime lock
// and settlement state lock.
func persistQuantumSettlementAuthorization(
	dir string,
	jobID string,
	txID string,
	proof usefulwork.Proof,
	reports []usefulwork.QuantumSettlementReport,
	config quantumStrictSettlementConfig,
) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("authorization store requires Linux")
	}

	path, err := quantumAuthorizationPath(dir, txID)
	if err != nil {
		return err
	}

	record := quantumSettlementAuthorizationRecord{
		Version: 1,
		JobID:   jobID,
		ProofID: proof.ID,
		TxID:    txID,
		Epoch:   config.Epoch,
		Policy:  config.Policy,
		Reports: reports,
	}

	if err := validateQuantumAuthorizationRecord(
		record, jobID, txID, proof,
	); err != nil {
		return err
	}

	data, err := json.Marshal(record)
	if err != nil {
		return err
	}

	data = append(data, '\n')

	if len(data) > quantumAuthorizationMaxBytes {
		return fmt.Errorf("authorization record too large")
	}

	temp, err := os.CreateTemp(
		dir, ".quantum-auth-pending-*",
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

	// Atomic publication without overwriting an existing record.
	if err := os.Link(temp.Name(), path); err != nil {
		if !os.IsExist(err) {
			return err
		}

		existing, readErr :=
			readQuantumSettlementAuthorization(
				dir, jobID, txID, proof,
			)
		if readErr != nil {
			return readErr
		}

		if !reflect.DeepEqual(existing, record) {
			return fmt.Errorf("authorization record conflict")
		}
	}

	return syncQuantumAuthorizationDirectory(dir)
}
