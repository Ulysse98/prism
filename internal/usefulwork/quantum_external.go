package usefulwork

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

type quantumWorkerRequest struct {
	Circuit string `json:"circuit"`
	Qubits  uint64 `json:"qubits"`
	Shots   uint64 `json:"shots"`
	Target  string `json:"target"`
}

type quantumWorkerResponse struct {
	OK       bool              `json:"ok"`
	Backend  string            `json:"backend"`
	Workload string            `json:"workload"`
	Shots    uint64            `json:"shots"`
	Counts   map[string]uint64 `json:"counts"`
	Error    string            `json:"error,omitempty"`
}

func executeExternalQuantumSimulation(
	task Task,
) ([]uint64, error) {

	qubits, shots, err :=
		QuantumSimulationParameters(task)
	if err != nil {
		return nil, err
	}

	target := os.Getenv(
		"PRISM_QUANTUM_TARGET",
	)
	if target == "" {
		target = "nvidia"
	}

	request := quantumWorkerRequest{
		Circuit: quantumCircuit(qubits),
		Qubits:  qubits,
		Shots:   shots,
		Target:  target,
	}

	payload, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf(
			"encode quantum worker request: %w",
			err,
		)
	}

	script := os.Getenv("PRISM_QUANTUM_SCRIPT")
	if script == "" {
		script =
			"/mnt/c/Users/ulyss/prism/scripts/prism_quantum_worker.py"
	}

	python := os.Getenv("PRISM_QUANTUM_PYTHON")
	if python == "" {
		python =
			"/home/ulyss/.venvs/prism-cudaq/bin/python"
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		30*time.Second,
	)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "wsl", python, script)
	} else {
		cmd = exec.CommandContext(ctx, python, script)
	}

	cmd.Stdin = bytes.NewReader(payload)

	var stdout bytes.Buffer
	var stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf(
			"quantum worker failed: %w: %s",
			err,
			stderr.String(),
		)
	}

	var response quantumWorkerResponse

	if err := json.Unmarshal(
		bytes.TrimSpace(stdout.Bytes()),
		&response,
	); err != nil {
		return nil, fmt.Errorf(
			"decode quantum worker response: %w: %s",
			err,
			stdout.String(),
		)
	}

	return validateQuantumWorkerResponse(response, target, qubits, shots)
}

func validateQuantumWorkerResponse(response quantumWorkerResponse, target string, qubits, shots uint64) ([]uint64, error) {
	if !response.OK {
		return nil, fmt.Errorf(
			"quantum worker error: %s",
			response.Error,
		)
	}

	if response.Shots != shots {
		return nil, fmt.Errorf(
			"quantum worker returned %d shots, expected %d",
			response.Shots,
			shots,
		)
	}

	if response.Backend != "cudaq:"+target {
		return nil, fmt.Errorf(
			"unexpected quantum worker backend: %s",
			response.Backend,
		)
	}

	if quantumCircuit(qubits) == "" || response.Workload != quantumCircuit(qubits) {
		return nil, fmt.Errorf(
			"unexpected quantum worker workload: %s",
			response.Workload,
		)
	}

	size := 1 << qubits
	if len(response.Counts) != size {
		return nil, fmt.Errorf("%s worker requires exactly %d states", response.Workload, size)
	}
	counts := make([]uint64, size)
	for i := range counts {
		state := fmt.Sprintf("%0*b", int(qubits), i)
		count, ok := response.Counts[state]
		if !ok {
			return nil, fmt.Errorf("missing quantum state: %s", state)
		}
		counts[i] = count
	}
	if err := verifyQuantumCounts(qubits, counts, shots); err != nil {
		return nil, err
	}

	return counts, nil
}
