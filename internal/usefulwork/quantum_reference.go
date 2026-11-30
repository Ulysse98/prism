package usefulwork

import (
	"fmt"
	"math"
)

const BellReferenceAlpha = 0.001

type BellReferenceReport struct {
	Model        string
	Shots        uint64
	Alpha        float64
	ObservedP00  float64
	MaxDeviation float64
}

func VerifyBellReference(
	counts []uint64,
	shots uint64,
) (BellReferenceReport, error) {

	report := BellReferenceReport{
		Model: "bell-ideal-v1",
		Shots: shots,
		Alpha: BellReferenceAlpha,
	}

	observed, tolerance, err := verifyIdealQuantumCounts(2, counts, shots)
	report.ObservedP00 = observed
	report.MaxDeviation = tolerance
	return report, err
}

// Bell and GHZ both yield equiprobable all-zero and all-one outcomes.
func verifyIdealQuantumCounts(qubits uint64, counts []uint64, shots uint64) (float64, float64, error) {
	if quantumCircuit(qubits) == "" || len(counts) != 1<<qubits {
		return 0, 0, fmt.Errorf("invalid quantum histogram width")
	}
	if shots == 0 || shots > 1_000_000 {
		return 0, 0, fmt.Errorf("invalid reference shot count: %d", shots)
	}

	var total uint64
	for _, count := range counts {
		if count > shots-total {
			return 0, 0, fmt.Errorf("quantum counts exceed shots")
		}
		total += count
	}

	if total != shots {
		return 0, 0, fmt.Errorf("quantum counts total mismatch")
	}

	for _, count := range counts[1 : len(counts)-1] {
		if count != 0 {
			return 0, 0, fmt.Errorf("unexpected intermediate measurement")
		}
	}
	observed := float64(counts[0]) / float64(shots)

	// Two-sided Hoeffding bound for Bernoulli(p=0.5).
	tolerance := math.Sqrt(
		math.Log(2.0/BellReferenceAlpha) / (2.0 * float64(shots)),
	)

	if math.Abs(observed-0.5) > tolerance {
		return observed, tolerance, fmt.Errorf(
			"quantum distribution outside reference bound: p0=%f tolerance=%f",
			observed,
			tolerance,
		)
	}

	return observed, tolerance, nil
}
