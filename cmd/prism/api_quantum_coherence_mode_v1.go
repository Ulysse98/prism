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
	quantumCoherenceModeFileV1     = "quantum-coherence-mode-v1.json"
	quantumCoherenceModeMaxBytesV1 = 4096
)

type quantumCoherenceModeRecordV1 struct {
	Version           uint8  `json:"version"`
	Mode              string `json:"mode"`
	ActivationEpoch   uint64 `json:"activation_epoch"`
	PolicyFingerprint string `json:"policy_fingerprint"`
}

func quantumCoherenceModePathV1(dir string) (
	string, error,
) {
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("missing coherence directory")
	}

	return filepath.Join(
		dir, quantumCoherenceModeFileV1,
	), nil
}

func validateQuantumCoherenceModeRecordV1(
	record quantumCoherenceModeRecordV1,
) error {
	if record.Version != 1 ||
		record.Mode != "ghz-coherence-v1" ||
		record.ActivationEpoch == 0 ||
		!validQuantumAuthorizationID(
			record.PolicyFingerprint,
		) {
		return fmt.Errorf("invalid coherence mode record")
	}

	return nil
}

func encodeQuantumCoherenceModeV1(
	record quantumCoherenceModeRecordV1,
) ([]byte, error) {
	if err := validateQuantumCoherenceModeRecordV1(
		record,
	); err != nil {
		return nil, err
	}

	data, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}

	return append(data, '\n'), nil
}

// Reads a canonical local marker under exclusive runtime
// ownership of a trusted private node data directory.
func readQuantumCoherenceModeV1(
	dir string,
) (quantumCoherenceModeRecordV1, error) {
	var zero quantumCoherenceModeRecordV1

	path, err := quantumCoherenceModePathV1(dir)
	if err != nil {
		return zero, err
	}

	info, err := os.Lstat(path)
	if err != nil {
		return zero, err
	}

	if !info.Mode().IsRegular() ||
		info.Mode().Perm()&0077 != 0 ||
		info.Size() <= 0 ||
		info.Size() > quantumCoherenceModeMaxBytesV1 {
		return zero, fmt.Errorf("invalid coherence mode file")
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
			"coherence mode file identity changed",
		)
	}

	data, err := io.ReadAll(io.LimitReader(
		file, quantumCoherenceModeMaxBytesV1+1,
	))
	if err != nil {
		return zero, err
	}

	if len(data) > quantumCoherenceModeMaxBytesV1 ||
		int64(len(data)) != info.Size() {
		return zero, fmt.Errorf(
			"changing coherence mode file",
		)
	}

	var record quantumCoherenceModeRecordV1

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&record); err != nil {
		return zero, err
	}

	var trailing any

	if err := decoder.Decode(&trailing); err != io.EOF {
		return zero, fmt.Errorf(
			"trailing coherence mode data",
		)
	}

	canonical, err := encodeQuantumCoherenceModeV1(
		record,
	)
	if err != nil {
		return zero, err
	}

	if !bytes.Equal(canonical, data) {
		return zero, fmt.Errorf(
			"noncanonical coherence mode record",
		)
	}

	return record, nil
}

func validateQuantumCoherenceActiveConfigV1(
	dir string,
	config *quantumStrictSettlementConfig,
) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("coherence mode requires Linux")
	}

	if config == nil ||
		config.Epoch == 0 ||
		config.Policy.Model != "ghz-ideal-v1" {
		return fmt.Errorf(
			"invalid strict coherence configuration",
		)
	}

	return verifyQuantumActiveSettlementPolicy(
		dir, *config,
	)
}

// Explicit initialization only, never automatic recovery.
//
// Caller must own the runtime lock and independently
// establish that the node is eligible for activation.
// No legacy migration is implemented by this primitive.
func initializeQuantumCoherenceModeV1(
	dir string,
	config *quantumStrictSettlementConfig,
) error {
	if err := validateQuantumCoherenceActiveConfigV1(
		dir, config,
	); err != nil {
		return err
	}

	return publishQuantumCoherenceModeV1(dir, config)
}

// Caller must hold the runtime lock, validate configuration,
// and establish eligibility before publishing this marker.
// Startup publishes it before recording the policy epoch.
func publishQuantumCoherenceModeV1(
	dir string,
	config *quantumStrictSettlementConfig,
) error {
	if config == nil ||
		config.Epoch == 0 ||
		config.Policy.Model != "ghz-ideal-v1" {
		return fmt.Errorf("invalid coherence activation")
	}

	path, err := quantumCoherenceModePathV1(dir)
	if err != nil {
		return err
	}

	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf(
			"coherence mode already initialized",
		)
	} else if !os.IsNotExist(err) {
		return err
	}

	fingerprint, err :=
		usefulwork.QuantumAuditPolicyFingerprint(
			config.Policy,
		)
	if err != nil {
		return err
	}

	record := quantumCoherenceModeRecordV1{
		Version:           1,
		Mode:              "ghz-coherence-v1",
		ActivationEpoch:   config.Epoch,
		PolicyFingerprint: fingerprint,
	}

	data, err := encodeQuantumCoherenceModeV1(record)
	if err != nil {
		return err
	}

	temp, err := os.CreateTemp(
		dir, ".quantum-coherence-mode-pending-*",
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

	// Never overwrite an existing activation marker.
	if err := os.Link(temp.Name(), path); err != nil {
		return err
	}

	return syncQuantumAuthorizationDirectory(dir)
}

// Experimental startup validation primitive.
//
// Enabled must be trusted server configuration.
// A disabled configuration is rejected when a marker
// exists, even if the marker itself is malformed.
//
// This is not yet connected to production startup.
func verifyQuantumCoherenceModeV1(
	dir string,
	config *quantumStrictSettlementConfig,
	enabled bool,
) error {
	path, err := quantumCoherenceModePathV1(dir)
	if err != nil {
		return err
	}

	if !enabled {
		_, err := os.Lstat(path)

		if os.IsNotExist(err) {
			return nil
		}

		if err != nil {
			return err
		}

		return fmt.Errorf(
			"coherence mode downgrade forbidden",
		)
	}

	if err := validateQuantumCoherenceActiveConfigV1(
		dir, config,
	); err != nil {
		return err
	}

	record, err := readQuantumCoherenceModeV1(dir)
	if err != nil {
		return err
	}

	if config.Epoch < record.ActivationEpoch {
		return fmt.Errorf(
			"coherence activation epoch rollback",
		)
	}

	journal := filepath.Join(
		dir, quantumStrictEpochJournalName,
	)

	matched := false

	_, exists, _, err :=
		readQuantumPolicyEpochJournalWithVisitor(
			journal,
			func(entry quantumAuditEpochRecord) {
				if entry.Epoch == record.ActivationEpoch &&
					entry.PolicyFingerprint ==
						record.PolicyFingerprint {
					matched = true
				}
			},
		)

	if err != nil {
		return err
	}

	if !exists || !matched {
		return fmt.Errorf(
			"coherence activation policy not trusted",
		)
	}

	return nil
}
