package usefulwork

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// Test-only, externally trusted ordered committee and slot. The result is
// evidence, never authority to sign, change a lock or advance a view.
type vc05EContext struct {
	slot [32]byte
	keys [4][32]byte
}
type vc05EChoice struct {
	view  uint64
	value [32]byte
}
type vc05EVote struct {
	id  byte
	sig []byte
}
type vc05EProof struct {
	choice vc05EChoice
	votes  []vc05EVote
}
type vc05EReport struct {
	id    byte
	proof *vc05EProof
	sig   []byte
}

var vc05EInvalid = errors.New("invalid view change evidence")
var vc05EConflict = errors.New("conflicting PREPARE certificates")
var vc05EEmpty = errors.New("no prepared value reported")

func (c vc05EContext) prefix(domain string) []byte {
	b := append([]byte("prism/v072/dqv05e/lab/"+domain+"/"), c.slot[:]...)
	for _, k := range c.keys {
		b = append(b, k[:]...)
	}
	return b
}
func (c vc05EContext) prepare(x vc05EChoice, i byte) []byte {
	b := binary.BigEndian.AppendUint64(c.prefix("PREPARE"), x.view)
	b = append(b, x.value[:]...)
	return append(b, i)
}
func (c vc05EContext) report(target uint64, r vc05EReport) []byte {
	b := binary.BigEndian.AppendUint64(c.prefix("REPORT"), target)
	b = append(b, r.id)
	if r.proof == nil {
		return append(b, 0)
	}
	p := r.proof
	b = binary.BigEndian.AppendUint64(append(b, 1), p.choice.view)
	b = append(b, p.choice.value[:]...)
	b = append(b, byte(len(p.votes)))
	for _, v := range p.votes {
		b = append(b, v.id)
		b = append(b, v.sig...)
	}
	return b
}
func (c vc05EContext) selectProof(target uint64, rs []vc05EReport) (vc05EChoice, error) {
	var zero, best vc05EChoice
	if target < 2 || len(rs) < 3 || len(rs) > 4 {
		return zero, vc05EInvalid
	}
	for i, k := range c.keys {
		if k == ([32]byte{}) {
			return zero, vc05EInvalid
		}
		for j := 0; j < i; j++ {
			if c.keys[j] == k {
				return zero, vc05EInvalid
			}
		}
	}
	var seen [4]bool
	values := map[uint64][32]byte{}
	conflict := false
	for _, r := range rs {
		if r.id >= 4 || seen[r.id] {
			return zero, vc05EInvalid
		}
		seen[r.id] = true
		if p := r.proof; p != nil {
			x := p.choice
			if x.view == 0 || x.view >= target || len(p.votes) < 3 || len(p.votes) > 4 {
				return zero, vc05EInvalid
			}
			for j, v := range p.votes {
				if v.id >= 4 || (j > 0 && p.votes[j-1].id >= v.id) || !ed25519.Verify(c.keys[v.id][:], c.prepare(x, v.id), v.sig) {
					return zero, vc05EInvalid
				}
			}
			if val, ok := values[x.view]; ok && val != x.value {
				conflict = true
			}
			values[x.view] = x.value
			if x.view > best.view {
				best = x
			}
		}
		if !ed25519.Verify(c.keys[r.id][:], c.report(target, r), r.sig) {
			return zero, vc05EInvalid
		}
	}
	if conflict {
		return zero, vc05EConflict
	}
	if best.view == 0 {
		return zero, vc05EEmpty
	}
	return best, nil
}

func TestDQV05ESelector(t *testing.T) {
	c := vc05EContext{slot: sha256.Sum256([]byte("test chain/epoch/job"))}
	var keys [4]ed25519.PrivateKey
	for i := range keys {
		seed := sha256.Sum256([]byte(fmt.Sprintf("public DQV05E fixture %d", i)))
		keys[i] = ed25519.NewKeyFromSeed(seed[:])
		copy(c.keys[i][:], keys[i].Public().(ed25519.PublicKey))
	}
	a, b := sha256.Sum256([]byte("A")), sha256.Sum256([]byte("B"))
	choices := map[byte]vc05EChoice{'a': {1, a}, 'b': {1, b}, 'A': {2, a}, 'B': {2, b}}
	proof := func(code byte) *vc05EProof {
		if code == '0' {
			return nil
		}
		x, ok := choices[code]
		if !ok {
			t.Fatal("unknown code")
		}
		p := &vc05EProof{choice: x}
		for i := byte(0); i < 3; i++ {
			p.votes = append(p.votes, vc05EVote{i, ed25519.Sign(keys[i], c.prepare(x, i))})
		}
		return p
	}
	seal := func(r *vc05EReport) { r.sig = ed25519.Sign(keys[r.id], c.report(3, *r)) }
	batch := func(pattern string) []vc05EReport {
		var rs []vc05EReport
		for i := 0; i < len(pattern); i++ {
			if pattern[i] == '-' {
				continue
			}
			r := vc05EReport{id: byte(i), proof: proof(pattern[i])}
			seal(&r)
			rs = append(rs, r)
		}
		return rs
	}
	check := func(t *testing.T, rs []vc05EReport, code byte) {
		t.Helper()
		got, e := c.selectProof(3, rs)
		var want error
		if code == '0' {
			want = vc05EEmpty
		}
		if e != want || got != choices[code] {
			t.Fatalf("expected %c, got %+v %v", code, got, e)
		}
	}
	t.Run("model_parity", func(t *testing.T) {
		data, e := os.ReadFile("testdata/dqv072/vectors.txt")
		if e != nil {
			t.Fatal(e)
		}
		seen := map[string]bool{}
		total := 0
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var pattern, answer string
			var n int
			if _, e := fmt.Sscan(line, &pattern, &answer, &n); e != nil || len(pattern) != 4 || len(answer) != 1 || seen[pattern] || n < 1 {
				t.Fatalf("bad vector %q", line)
			}
			seen[pattern] = true
			total += n
			rs := batch(pattern)
			check(t, rs, answer[0])
			for i, j := 0, len(rs)-1; i < j; i, j = i+1, j-1 {
				rs[i], rs[j] = rs[j], rs[i]
			}
			check(t, rs, answer[0])
		}
		if len(seen) != 217 || total != 16735 {
			t.Fatal("coverage")
		}
		t.Log("PARITY_OK 217 report sets, 16735 histories")
	})
	t.Run("empty_middle", func(t *testing.T) { check(t, batch("0aa-"), 'a') })
	t.Run("late_older", func(t *testing.T) { check(t, batch("0B-a"), 'B') })
	t.Run("empty_reports", func(t *testing.T) { check(t, batch("000-"), '0') })
	t.Run("four_votes", func(t *testing.T) {
		rs := batch("a000")
		p := rs[0].proof
		p.votes = append(p.votes, vc05EVote{3, ed25519.Sign(keys[3], c.prepare(p.choice, 3))})
		seal(&rs[0])
		check(t, rs, 'a')
	})
	for _, name := range []string{"minority", "duplicate_report", "duplicate_vote", "bad_prepare", "bad_report", "wrong_target", "wrong_slot", "wrong_committee", "future", "zero_view", "conflict", "lower_conflict", "unordered", "short_proof", "unknown_member", "duplicate_key", "substitution"} {
		t.Run(name, func(t *testing.T) {
			rs := batch("a00-")
			ctx := c
			target := uint64(3)
			want := vc05EInvalid
			p := rs[0].proof
			switch name {
			case "minority":
				rs = rs[:2]
			case "duplicate_report":
				rs[2] = rs[1]
			case "duplicate_vote":
				p.votes[2] = p.votes[1]
				seal(&rs[0])
			case "bad_prepare":
				p.votes[0].sig[0] ^= 1
				seal(&rs[0])
			case "bad_report":
				rs[2].sig[0] ^= 1
			case "wrong_target":
				target = 4
			case "wrong_slot":
				ctx.slot[0] ^= 1
			case "wrong_committee":
				ctx.keys[0], ctx.keys[3] = ctx.keys[3], ctx.keys[0]
			case "future", "zero_view":
				p.choice.view = 3
				if name == "zero_view" {
					p.choice.view = 0
				}
				for i, v := range p.votes {
					p.votes[i].sig = ed25519.Sign(keys[i], c.prepare(p.choice, v.id))
				}
				seal(&rs[0])
			case "conflict":
				rs = batch("ab0-")
				want = vc05EConflict
			case "lower_conflict":
				rs = batch("Aab0")
				want = vc05EConflict
			case "unordered":
				p.votes[0], p.votes[1] = p.votes[1], p.votes[0]
				seal(&rs[0])
			case "short_proof":
				p.votes = p.votes[:2]
				seal(&rs[0])
			case "unknown_member":
				rs[2].id = 4
			case "duplicate_key":
				ctx.keys[3] = ctx.keys[1]
			case "substitution":
				rs[0].proof = proof('B')
			}
			got, e := ctx.selectProof(target, rs)
			if e != want || got != (vc05EChoice{}) {
				t.Fatalf("expected %v, got %+v %v", want, got, e)
			}
		})
	}
}

// A trusted local snapshot for one context, supplied by value.
// Diagnostic only. None of the returned labels authorizes a vote or unlock.
type vc05FSnapshot struct {
	context vc05EContext
	held    bool
	choice  vc05EChoice
}

func (c vc05EContext) inspectLock(target uint64, rs []vc05EReport, local vc05FSnapshot) (string, error) {
	if local.context != c || target < 2 {
		return "", vc05EInvalid
	}
	if local.held {
		if local.choice.view == 0 || local.choice.view >= target {
			return "", vc05EInvalid
		}
	} else if local.choice != (vc05EChoice{}) {
		return "", vc05EInvalid
	}
	best, e := c.selectProof(target, rs)
	if e == vc05EEmpty {
		return "empty", nil
	}
	if e != nil {
		return "", e
	}
	if !local.held {
		return "unlocked", nil
	}
	for _, r := range rs {
		if r.proof == nil {
			continue
		}
		x := r.proof.choice
		if x.view == local.choice.view && x.value != local.choice.value {
			return "conflict", nil
		}
	}
	switch {
	case best.view < local.choice.view:
		return "stale", nil
	case best.value != local.choice.value:
		return "divergent", nil
	case best.view == local.choice.view:
		return "same", nil
	default:
		return "newer_same", nil
	}
}

func TestDQV05FLock(t *testing.T) {
	c := vc05EContext{slot: sha256.Sum256([]byte("test chain/epoch/job"))}
	var keys [4]ed25519.PrivateKey
	for i := range keys {
		seed := sha256.Sum256([]byte(fmt.Sprintf("public DQV05E fixture %d", i)))
		keys[i] = ed25519.NewKeyFromSeed(seed[:])
		copy(c.keys[i][:], keys[i].Public().(ed25519.PublicKey))
	}
	a, b := sha256.Sum256([]byte("A")), sha256.Sum256([]byte("B"))
	choices := map[byte]vc05EChoice{'a': {1, a}, 'b': {1, b}, 'A': {2, a}, 'B': {2, b}}
	proof := func(code byte) *vc05EProof {
		if code == '0' {
			return nil
		}
		x, ok := choices[code]
		if !ok {
			t.Fatal("unknown code")
		}
		p := &vc05EProof{choice: x}
		for i := byte(0); i < 3; i++ {
			p.votes = append(p.votes, vc05EVote{i, ed25519.Sign(keys[i], c.prepare(x, i))})
		}
		return p
	}
	seal := func(r *vc05EReport) { r.sig = ed25519.Sign(keys[r.id], c.report(3, *r)) }
	batch := func(pattern string) []vc05EReport {
		var rs []vc05EReport
		for i := 0; i < len(pattern); i++ {
			if pattern[i] == '-' {
				continue
			}
			r := vc05EReport{id: byte(i), proof: proof(pattern[i])}
			seal(&r)
			rs = append(rs, r)
		}
		return rs
	}

	t.Run("matrix", func(t *testing.T) {
		data, e := os.ReadFile("testdata/dqv072/matrix.txt")
		if e != nil {
			t.Fatal(e)
		}
		seen := map[string]bool{}
		counts := map[string]int{}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var pattern, code, want string
			if _, e := fmt.Sscan(line, &pattern, &code, &want); e != nil || len(pattern) != 4 || len(code) != 1 || !strings.Contains("0abAB", code) || seen[pattern+code] {
				t.Fatalf("bad row %q", line)
			}
			seen[pattern+code] = true
			local := vc05FSnapshot{c, code != "0", choices[code[0]]}
			got, e := c.inspectLock(3, batch(pattern), local)
			if e != nil || got != want {
				t.Fatalf("%s got %q %v", line, got, e)
			}
			counts[got]++
		}
		if len(seen) != 1085 {
			t.Fatal("matrix incomplete")
		}
		t.Logf("LOCK_MATRIX_OK %d %v", len(seen), counts)
	})
	for _, name := range []string{"wrong_slot", "wrong_committee", "future_lock", "zero_lock", "undeclared", "invalid_signature", "cert_conflict", "lower_conflict", "empty_held", "newer_other", "order"} {
		t.Run(name, func(t *testing.T) {
			l := vc05FSnapshot{c, true, choices['a']}
			rs := batch("A00-")
			want := ""
			expected := vc05EInvalid
			switch name {
			case "wrong_slot":
				l.context.slot[0] ^= 1
			case "wrong_committee":
				l.context.keys[0], l.context.keys[1] = l.context.keys[1], l.context.keys[0]
			case "future_lock":
				l.choice.view = 3
			case "zero_lock":
				l.choice.view = 0
			case "undeclared":
				l.held = false
			case "invalid_signature":
				rs[2].sig[0] ^= 1
			case "cert_conflict":
				rs = batch("Aab0")
				expected = vc05EConflict
			case "lower_conflict":
				rs = batch("Ab0-")
				want = "conflict"
				expected = nil
			case "empty_held":
				rs = batch("000-")
				want = "empty"
				expected = nil
			case "newer_other":
				rs = batch("B00-")
				want = "divergent"
				expected = nil
			case "order":
				rs = batch("0aA0")
				want = "newer_same"
				expected = nil
			}
			for pass := 0; pass < 2; pass++ {
				got, e := c.inspectLock(3, rs, l)
				if got != want || e != expected {
					t.Fatalf("expected %q %v, got %q %v", want, expected, got, e)
				}
				for i, j := 0, len(rs)-1; i < j; i, j = i+1, j-1 {
					rs[i], rs[j] = rs[j], rs[i]
				}
			}
		})
	}
}
