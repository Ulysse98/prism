package usefulwork

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

const (
	GHZCoherenceEvidenceVersionV1        = 1
	GHZCoherenceShotsV1           uint64 = 4096

	ghzCoherenceDomainV1 = "Prism/GHZCoherenceEvidence/v1\x00"
)

// GHZCoherenceEvidenceV1 is an experimental commitment
// format, not a proof of quantum execution.
//
// Basis order: ZZZ, XXX, XYY, YXY, YYX.
// State order: binary indices 000 through 111.
type GHZCoherenceEvidenceV1 struct {
	Shots  uint64
	Counts [5][8]uint64
}

func NormalizeGHZCoherenceEvidenceV1(
	shots uint64,
	histograms map[string]map[string]uint64,
) (GHZCoherenceEvidenceV1, error) {
	var result GHZCoherenceEvidenceV1

	bases := [...]string{
		"ZZZ", "XXX", "XYY", "YXY", "YYX",
	}

	if shots != GHZCoherenceShotsV1 {
		return result, fmt.Errorf("unsupported shot count")
	}

	if len(histograms) != len(bases) {
		return result, fmt.Errorf("invalid basis count")
	}

	result.Shots = shots

	for i, basis := range bases {
		hist, ok := histograms[basis]

		if !ok || hist == nil || len(hist) > 8 {
			return GHZCoherenceEvidenceV1{},
				fmt.Errorf("invalid histogram: %s", basis)
		}

		for state, count := range hist {
			if len(state) != 3 {
				return GHZCoherenceEvidenceV1{},
					fmt.Errorf("invalid state length")
			}

			index := 0

			for j := 0; j < len(state); j++ {
				index <<= 1

				switch state[j] {
				case '0':
				case '1':
					index++
				default:
					return GHZCoherenceEvidenceV1{},
						fmt.Errorf("invalid state bit")
				}
			}

			result.Counts[i][index] = count
		}
	}

	if err := result.Validate(); err != nil {
		return GHZCoherenceEvidenceV1{}, err
	}

	return result, nil
}

// Validate checks structural integrity only.
// It does not evaluate Mermin or physical coherence.
func (e GHZCoherenceEvidenceV1) Validate() error {
	if e.Shots != GHZCoherenceShotsV1 {
		return fmt.Errorf("invalid evidence shot count")
	}

	for basis, hist := range e.Counts {
		var total uint64

		for _, count := range hist {
			// Reject oversized counters before addition.
			if count > e.Shots-total {
				return fmt.Errorf(
					"basis %d: counts exceed shots",
					basis,
				)
			}

			total += count
		}

		if total != e.Shots {
			return fmt.Errorf(
				"basis %d: incomplete histogram",
				basis,
			)
		}
	}

	return nil
}

// CanonicalBytes returns the versioned binary preimage.
// Sparse and explicit-zero histograms normalize equally.
func (e GHZCoherenceEvidenceV1) CanonicalBytes() (
	[]byte, error,
) {
	if err := e.Validate(); err != nil {
		return nil, err
	}

	out := make(
		[]byte, 0,
		len(ghzCoherenceDomainV1)+41*8,
	)

	out = append(out, ghzCoherenceDomainV1...)
	out = binary.BigEndian.AppendUint64(out, e.Shots)

	for _, hist := range e.Counts {
		for _, count := range hist {
			out = binary.BigEndian.AppendUint64(
				out, count,
			)
		}
	}

	return out, nil
}

func (e GHZCoherenceEvidenceV1) Digest() (
	[32]byte, error,
) {
	data, err := e.CanonicalBytes()
	if err != nil {
		return [32]byte{}, err
	}

	return sha256.Sum256(data), nil
}
