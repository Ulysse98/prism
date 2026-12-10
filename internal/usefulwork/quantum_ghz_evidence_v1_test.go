package usefulwork

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"testing"
)

func qpb03Evidence(
	t *testing.T,
	counts merminCountsV071,
) GHZCoherenceEvidenceV1 {
	t.Helper()

	e, err := NormalizeGHZCoherenceEvidenceV1(
		4096, counts,
	)
	if err != nil {
		t.Fatal(err)
	}

	return e
}

func qpb03Digest(
	t *testing.T,
	e GHZCoherenceEvidenceV1,
) [32]byte {
	t.Helper()

	digest, err := e.Digest()
	if err != nil {
		t.Fatal(err)
	}

	return digest
}

func TestQPB03GoldenVectors(t *testing.T) {
	a := idealMerminCountsV071()
	b := idealMerminCountsV071()

	b["XXX"]["000"] += 256
	b["XXX"]["011"] -= 256

	tests := []struct {
		name   string
		counts merminCountsV071
		want   string
	}{
		{
			"Original",
			a,
			"dee29af398ff7e8767212fbad1d867c490a94cec771ee5eb6ab5fa6c29aee678",
		},
		{
			"SameScoreSubstitute",
			b,
			"038a134b42552ad9f6578571836b5a5b4bf495709442df651abffb25498075c3",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			metrics, err := verifyGHZMerminV071(
				tc.counts,
			)
			if err != nil {
				t.Fatal(err)
			}

			if metrics.Mermin != 4 ||
				metrics.Fidelity != 1 {
				t.Fatalf("unexpected metrics: %+v", metrics)
			}

			e := qpb03Evidence(t, tc.counts)

			raw, err := e.CanonicalBytes()
			if err != nil {
				t.Fatal(err)
			}

			if len(raw) != 358 {
				t.Fatalf("preimage length=%d", len(raw))
			}

			d := qpb03Digest(t, e)
			got := hex.EncodeToString(d[:])

			if got != tc.want {
				t.Fatalf("got=%s want=%s", got, tc.want)
			}

			t.Logf(
				"M=%.6f F=%.6f digest=%s",
				metrics.Mermin,
				metrics.Fidelity,
				got,
			)
		})
	}

	if qpb03Digest(t, qpb03Evidence(t, a)) ==
		qpb03Digest(t, qpb03Evidence(t, b)) {
		t.Fatal("same-score substitution not distinguished")
	}
}

func TestQPB03CanonicalNormalization(t *testing.T) {
	sparse := idealMerminCountsV071()
	dense := make(merminCountsV071)

	for i := len(merminBasesV071) - 1; i >= 0; i-- {
		basis := merminBasesV071[i]
		dense[basis] = make(map[string]uint64)

		for state := 7; state >= 0; state-- {
			key := fmt.Sprintf("%03b", state)
			dense[basis][key] = sparse[basis][key]
		}
	}

	a := qpb03Evidence(t, sparse)
	b := qpb03Evidence(t, dense)

	rawA, err := a.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}

	rawB, err := b.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(rawA, rawB) {
		t.Fatal("non-canonical encoding")
	}

	if qpb03Digest(t, a) != qpb03Digest(t, b) {
		t.Fatal("equivalent histograms differ")
	}

	t.Log("PASS: ordering and explicit zero normalization")
}

func TestQPB03EveryBasisCommitted(t *testing.T) {
	original := qpb03Evidence(
		t, idealMerminCountsV071(),
	)

	expected := qpb03Digest(t, original)

	for i, basis := range merminBasesV071 {
		t.Run(basis, func(t *testing.T) {
			modified := original

			from, to := 0, 7

			if i == 1 {
				from, to = 0, 3
			} else if i > 1 {
				from, to = 1, 2
			}

			modified.Counts[i][from]--
			modified.Counts[i][to]++

			if qpb03Digest(t, modified) == expected {
				t.Fatal("basis mutation not committed")
			}

			t.Log("PASS: basis mutation changes digest")
		})
	}
}

func TestQPB03RejectMalformedEvidence(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(merminCountsV071)
	}{
		{
			"MissingBasis",
			func(c merminCountsV071) {
				delete(c, "XXX")
			},
		},
		{
			"UnknownBasis",
			func(c merminCountsV071) {
				c["YYY"] = c["XXX"]
				delete(c, "XXX")
			},
		},
		{
			"InvalidBit",
			func(c merminCountsV071) {
				c["XXX"]["00X"] = 0
			},
		},
		{
			"InvalidStateLength",
			func(c merminCountsV071) {
				c["XXX"]["00"] = 0
			},
		},
		{
			"WrongTotal",
			func(c merminCountsV071) {
				c["XXX"]["000"]--
			},
		},
		{
			"Overflow",
			func(c merminCountsV071) {
				c["XXX"]["000"] = ^uint64(0)
			},
		},
		{
			"NilHistogram",
			func(c merminCountsV071) {
				c["XXX"] = nil
			},
		},
		{
			"EmptyHistogram",
			func(c merminCountsV071) {
				c["XXX"] = map[string]uint64{}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := idealMerminCountsV071()
			tc.mutate(c)

			_, err := NormalizeGHZCoherenceEvidenceV1(
				4096, c,
			)

			if err == nil {
				t.Fatal("malformed evidence accepted")
			}

			t.Logf("REJECT: %v", err)
		})
	}
}

func TestQPB03RejectInvalidShots(t *testing.T) {
	for _, shots := range []uint64{
		0, 1, 4095, 4097, ^uint64(0),
	} {
		_, err := NormalizeGHZCoherenceEvidenceV1(
			shots, idealMerminCountsV071(),
		)

		if err == nil {
			t.Fatalf("invalid shots accepted: %d", shots)
		}
	}
}

func TestQPB03RejectDirectStructMutation(t *testing.T) {
	e := qpb03Evidence(
		t, idealMerminCountsV071(),
	)

	e.Counts[0][0] = ^uint64(0)

	digest, err := e.Digest()
	if err == nil || digest != ([32]byte{}) {
		t.Fatal("invalid struct produced digest")
	}

	e = GHZCoherenceEvidenceV1{}

	if _, err := e.CanonicalBytes(); err == nil {
		t.Fatal("zero evidence accepted")
	}
}
