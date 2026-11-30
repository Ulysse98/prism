package usefulwork

import "testing"

func TestGHZReferenceAdversarialV071(t *testing.T) {
	const shots uint64 = 4096

	tests := []struct {
		name   string
		counts []uint64
		valid  bool
	}{
		{
			"Balanced",
			[]uint64{2048, 0, 0, 0, 0, 0, 0, 2048},
			true,
		},
		{
			"ObservedGPU",
			[]uint64{2044, 0, 0, 0, 0, 0, 0, 2052},
			true,
		},
		{
			"ForbiddenState",
			[]uint64{2047, 1, 0, 0, 0, 0, 0, 2048},
			false,
		},
		{
			"CollapsedZero",
			[]uint64{4096, 0, 0, 0, 0, 0, 0, 0},
			false,
		},
		{
			"CollapsedOne",
			[]uint64{0, 0, 0, 0, 0, 0, 0, 4096},
			false,
		},
		{
			"WrongTotal",
			[]uint64{2047, 0, 0, 0, 0, 0, 0, 2048},
			false,
		},
		{
			"WrongDimension",
			[]uint64{2048, 0, 0, 2048},
			false,
		},
		{
			"EmptyHistogram",
			[]uint64{},
			false,
		},
		{
			"CounterOverflow",
			[]uint64{^uint64(0), 0, 0, 0, 0, 0, 0, 4097},
			false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := verifyIdealQuantumCounts(
				3, tc.counts, shots,
			)

			if tc.valid && err != nil {
				t.Fatalf("valid GHZ rejected: %v", err)
			}

			if !tc.valid && err == nil {
				t.Fatal("invalid GHZ accepted")
			}

			t.Logf("expectedValid=%v error=%v",
				tc.valid, err)
		})
	}
}
