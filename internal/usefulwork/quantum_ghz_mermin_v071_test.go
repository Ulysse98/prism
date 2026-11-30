package usefulwork

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

const merminShotsV071 uint64 = 4096

var merminBasesV071 = []string{
	"ZZZ", "XXX", "XYY", "YXY", "YYX",
}

type merminCountsV071 map[string]map[string]uint64

type merminResultV071 struct {
	Mermin   float64
	Fidelity float64
}

func verifyGHZMerminV071(
	counts merminCountsV071,
) (merminResultV071, error) {
	var result merminResultV071

	if len(counts) != len(merminBasesV071) {
		return result, fmt.Errorf("invalid basis count")
	}

	exp := make(map[string]float64)

	for _, basis := range merminBasesV071 {
		hist, ok := counts[basis]
		if !ok {
			return result, fmt.Errorf(
				"missing basis %s", basis,
			)
		}

		var total uint64
		var even uint64
		var zCounts [8]uint64

		for bits, n := range hist {
			if len(bits) != 3 {
				return result, fmt.Errorf(
					"invalid bitstring",
				)
			}

			index := 0
			ones := 0

			for _, bit := range bits {
				index <<= 1
				switch bit {
				case '0':
				case '1':
					index++
					ones++
				default:
					return result, fmt.Errorf(
						"invalid measurement bit",
					)
				}
			}

			// Check before addition to prevent overflow.
			if n > merminShotsV071-total {
				return result, fmt.Errorf(
					"counts exceed shots: %s", basis,
				)
			}

			total += n
			zCounts[index] = n

			if ones%2 == 0 {
				even += n
			}
		}

		if total != merminShotsV071 {
			return result, fmt.Errorf(
				"wrong shot total: %s", basis,
			)
		}

		if basis == "ZZZ" {
			_, _, err := verifyIdealQuantumCounts(
				3,
				zCounts[:],
				merminShotsV071,
			)
			if err != nil {
				return result, err
			}
		}

		exp[basis] = 2*float64(even)/
			float64(total) - 1
	}

	result.Mermin = exp["XXX"] -
		exp["XYY"] -
		exp["YXY"] -
		exp["YYX"]

	z := counts["ZZZ"]

	support := float64(z["000"]+z["111"]) /
		float64(merminShotsV071)

	result.Fidelity = support/2 +
		result.Mermin/8

	// Experimental noiseless GHZ+ policy.
	if result.Mermin < 3.9 {
		return result, fmt.Errorf(
			"GHZ+ coherence rejected: M=%.6f",
			result.Mermin,
		)
	}

	return result, nil
}

func idealMerminCountsV071() merminCountsV071 {
	even := func() map[string]uint64 {
		return map[string]uint64{
			"000": 1024, "011": 1024,
			"101": 1024, "110": 1024,
		}
	}

	odd := func() map[string]uint64 {
		return map[string]uint64{
			"001": 1024, "010": 1024,
			"100": 1024, "111": 1024,
		}
	}

	return merminCountsV071{
		"ZZZ": {"000": 2048, "111": 2048},
		"XXX": even(),
		"XYY": odd(),
		"YXY": odd(),
		"YYX": odd(),
	}
}

func TestGHZMerminAdversarialV071(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(merminCountsV071)
		valid  bool
	}{
		{
			"IdealGHZPlus",
			func(c merminCountsV071) {},
			true,
		},
		{
			"MissingBasis",
			func(c merminCountsV071) {
				delete(c, "XXX")
			},
			false,
		},
		{
			"UnknownBasis",
			func(c merminCountsV071) {
				c["YYY"] = c["XXX"]
				delete(c, "XXX")
			},
			false,
		},
		{
			"WrongShots",
			func(c merminCountsV071) {
				c["XXX"]["000"]--
			},
			false,
		},
		{
			"CounterOverflow",
			func(c merminCountsV071) {
				c["XXX"]["000"] = ^uint64(0)
			},
			false,
		},
		{
			"InvalidBitstring",
			func(c merminCountsV071) {
				c["XXX"]["00X"] = 1
			},
			false,
		},
		{
			"ForbiddenZState",
			func(c merminCountsV071) {
				c["ZZZ"]["000"]--
				c["ZZZ"]["001"]++
			},
			false,
		},
		{
			"WrongPhase",
			func(c merminCountsV071) {
				c["XXX"] = c["XYY"]
			},
			false,
		},
		{
			"ClassicalMixture",
			func(c merminCountsV071) {
				for _, b := range merminBasesV071[1:] {
					c[b] = map[string]uint64{
						"000": 512, "001": 512,
						"010": 512, "011": 512,
						"100": 512, "101": 512,
						"110": 512, "111": 512,
					}
				}
			},
			false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			counts := idealMerminCountsV071()
			tc.mutate(counts)

			result, err := verifyGHZMerminV071(
				counts,
			)

			if (err == nil) != tc.valid {
				t.Fatalf(
					"unexpected result: %+v err=%v",
					result, err,
				)
			}

			t.Logf(
				"M=%.6f F=%.6f error=%v",
				result.Mermin,
				result.Fidelity,
				err,
			)
		})
	}
}

func TestGHZMerminCUDAQEvidenceV071(t *testing.T) {
	path := os.Getenv("PRISM_MERMIN_EVIDENCE")
	if path == "" {
		t.Skip("set PRISM_MERMIN_EVIDENCE")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var evidence struct {
		Target  string `json:"target"`
		Shots   uint64 `json:"shots_per_basis"`
		Results map[string]struct {
			Counts merminCountsV071 `json:"counts"`
		} `json:"results"`
	}

	if err := json.Unmarshal(raw, &evidence); err != nil {
		t.Fatal(err)
	}

	if evidence.Target != "nvidia" ||
		evidence.Shots != merminShotsV071 {
		t.Fatal("unexpected evidence metadata")
	}

	for _, state := range []string{
		"GHZ+", "GHZ-", "MIX",
	} {
		t.Run(state, func(t *testing.T) {
			entry, ok := evidence.Results[state]
			if !ok {
				t.Fatal("missing evidence state")
			}

			result, err := verifyGHZMerminV071(
				entry.Counts,
			)

			switch state {
			case "GHZ+":
				if err != nil || result.Mermin != 4 {
					t.Fatalf(
						"unexpected GHZ+: %+v %v",
						result, err,
					)
				}

			case "GHZ-":
				if err == nil || result.Mermin != -4 {
					t.Fatalf(
						"unexpected GHZ-: %+v %v",
						result, err,
					)
				}

			case "MIX":
				if err == nil ||
					result.Mermin < -0.4 ||
					result.Mermin > 0.4 {
					t.Fatalf(
						"unexpected MIX: %+v %v",
						result, err,
					)
				}
			}

			t.Logf(
				"state=%s M=%.6f F=%.6f error=%v",
				state,
				result.Mermin,
				result.Fidelity,
				err,
			)
		})
	}
}
