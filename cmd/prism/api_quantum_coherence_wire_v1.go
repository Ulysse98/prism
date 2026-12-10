package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"prism/internal/usefulwork"
)

const (
	quantumCoherenceHTTPMaxBytesV1  = 256 << 10
	quantumCompletionJSONMaxDepthV1 = 64
)

// Reject ambiguous object keys before typed decoding.
// Case-insensitive collisions are rejected because
// encoding/json accepts case-insensitive field matches.
func scanQuantumCompletionJSONV1(
	decoder *json.Decoder,
	token json.Token,
	depth int,
) error {
	if depth > quantumCompletionJSONMaxDepthV1 {
		return fmt.Errorf("completion JSON depth exceeded")
	}

	delim, composite := token.(json.Delim)
	if !composite {
		return nil
	}

	switch delim {
	case '{':
		seen := make(map[string]struct{})

		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}

			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("invalid JSON object key")
			}

			// All protocol field names are ASCII.
			for i := 0; i < len(key); i++ {
				if key[i] >= 128 {
					return fmt.Errorf(
						"non-ASCII completion field",
					)
				}
			}

			folded := strings.ToLower(key)

			if _, duplicate := seen[folded]; duplicate {
				return fmt.Errorf(
					"duplicate completion JSON field",
				)
			}

			seen[folded] = struct{}{}

			value, err := decoder.Token()
			if err != nil {
				return err
			}

			if err := scanQuantumCompletionJSONV1(
				decoder, value, depth+1,
			); err != nil {
				return err
			}
		}

		end, err := decoder.Token()
		if err != nil {
			return err
		}

		if end != json.Delim('}') {
			return fmt.Errorf("invalid JSON object")
		}

	case '[':
		for decoder.More() {
			value, err := decoder.Token()
			if err != nil {
				return err
			}

			if err := scanQuantumCompletionJSONV1(
				decoder, value, depth+1,
			); err != nil {
				return err
			}
		}

		end, err := decoder.Token()
		if err != nil {
			return err
		}

		if end != json.Delim(']') {
			return fmt.Errorf("invalid JSON array")
		}

	default:
		return fmt.Errorf("unexpected JSON delimiter")
	}

	return nil
}

func validateQuantumCompletionJSONV1(
	data []byte,
) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("invalid completion UTF-8")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	first, err := decoder.Token()
	if err != nil {
		return err
	}

	if first != json.Delim('{') {
		return fmt.Errorf("completion must be a JSON object")
	}

	if err := scanQuantumCompletionJSONV1(
		decoder, first, 1,
	); err != nil {
		return err
	}

	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("unexpected trailing completion data")
	}

	return nil
}

func decodeQuantumCompletionStrictV1(
	data []byte,
	target any,
) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(target); err != nil {
		return err
	}

	var trailing any

	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON data")
	}

	return nil
}

// Slices and pointer counters deliberately prevent
// silent fixed-array truncation, omitted counters
// and null-to-zero conversion at the wire boundary.
type quantumCoherenceWireEvidenceV1 struct {
	Shots  *uint64     `json:"shots"`
	Counts [][]*uint64 `json:"counts"`
}

type quantumCoherenceWireBundleV1 struct {
	Evidence       *quantumCoherenceWireEvidenceV1          `json:"evidence"`
	Authorizations []usefulwork.GHZCoherenceAuthorizationV1 `json:"authorizations"`
}

func decodeQuantumCoherenceBundleV1(
	raw json.RawMessage,
) (*quantumCoherenceBundleV1, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	var wire quantumCoherenceWireBundleV1

	if err := decodeQuantumCompletionStrictV1(
		raw, &wire,
	); err != nil {
		return nil, err
	}

	if wire.Evidence == nil ||
		wire.Evidence.Shots == nil {
		return nil, fmt.Errorf("missing coherence evidence")
	}

	if len(wire.Evidence.Counts) != 5 {
		return nil, fmt.Errorf("expected exactly five bases")
	}

	if len(wire.Authorizations) == 0 ||
		len(wire.Authorizations) > 64 {
		return nil, fmt.Errorf(
			"invalid wire authorization count",
		)
	}

	evidence := usefulwork.GHZCoherenceEvidenceV1{
		Shots: *wire.Evidence.Shots,
	}

	for i, histogram := range wire.Evidence.Counts {
		if len(histogram) != 8 {
			return nil, fmt.Errorf(
				"expected eight counters in basis %d",
				i,
			)
		}

		for j, count := range histogram {
			if count == nil {
				return nil, fmt.Errorf(
					"null coherence counter",
				)
			}

			evidence.Counts[i][j] = *count
		}
	}

	if err := evidence.Validate(); err != nil {
		return nil, err
	}

	return &quantumCoherenceBundleV1{
		Evidence:       evidence,
		Authorizations: wire.Authorizations,
	}, nil
}

func decodeComputeCompletionV1(
	data []byte,
) (
	apiComputeCompleteJobRequest,
	*quantumCoherenceBundleV1,
	error,
) {
	var zero apiComputeCompleteJobRequest

	if err := validateQuantumCompletionJSONV1(
		data,
	); err != nil {
		return zero, nil, err
	}

	var payload apiComputeCompleteJobRequest

	if err := decodeQuantumCompletionStrictV1(
		data, &payload,
	); err != nil {
		return zero, nil, err
	}

	bundle, err := decodeQuantumCoherenceBundleV1(
		payload.QuantumCoherence,
	)
	if err != nil {
		return zero, nil, err
	}

	return payload, bundle, nil
}
