package usefulwork

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Read-only diagnostic. The caller supplies one fresh challenge per collection.
// No signing permission, atomic read/write transaction, or network transport.
type vc05JReply struct {
	id        byte
	state     vc05GState
	signature []byte
}

var err05JInput = errors.New("invalid witness response")
var err05JLocal = errors.New("inconsistent local pair")
var err05JBehind = errors.New("higher witness floor reported")
var err05JLock = errors.New("different witness lock")
var err05JQuorum = errors.New("no three matching reports")

func vc05JMessage(nonce [32]byte, id byte, s vc05GState) ([]byte, error) {
	data, e := s.encode()
	if e != nil {
		return nil, e
	}
	msg := append([]byte("prism/dqv05j/lab/floor-response/v1/"), nonce[:]...)
	msg = append(msg, id)
	return append(msg, data...), nil
}
func vc05JInspect(ref, local string, c vc05EContext, nonce [32]byte, rs []vc05JReply) error {
	if nonce == ([32]byte{}) || len(rs) > 4 {
		return err05JInput
	}
	for i, k := range c.keys {
		if k == ([32]byte{}) {
			return err05JInput
		}
		for j := 0; j < i; j++ {
			if k == c.keys[j] {
				return err05JInput
			}
		}
	}
	ai, e := os.Stat(ref)
	if e != nil {
		return e
	}
	bi, e := os.Stat(local)
	if e != nil {
		return e
	}
	if os.SameFile(ai, bi) {
		return err05JLocal
	}
	a, e := vc05GRead(ref, c)
	if e != nil {
		return e
	}
	b, e := vc05GRead(local, c)
	if e != nil {
		return e
	}
	if a != b {
		return err05JLocal
	}
	var seen [4]bool
	matches := 0
	higher, different := false, false
	for _, r := range rs {
		if r.id >= 4 || seen[r.id] || r.state.local.context != c {
			return err05JInput
		}
		seen[r.id] = true
		msg, e := vc05JMessage(nonce, r.id, r.state)
		if e != nil || !ed25519.Verify(c.keys[r.id][:], msg, r.signature) {
			return err05JInput
		}
		if r.state.local != a.local {
			different = true
		}
		if r.state.floor > a.floor {
			higher = true
		}
		if r.state == a {
			matches++
		}
	}
	if different {
		return err05JLock
	}
	if higher {
		return err05JBehind
	}
	if matches < 3 {
		return err05JQuorum
	}
	return nil
}

func TestDQV05JWitness(t *testing.T) {
	for _, name := range []string{"three", "four", "one_stale", "two_only", "split", "dual_restore", "higher_dissent", "other_lock", "duplicate", "damaged", "old_challenge", "wrong_context", "local_mismatch", "nonce_reuse_control", "lost_majority_control"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			root := t.TempDir()
			ref, local := filepath.Join(root, "ref"), filepath.Join(root, "local")
			old := vc05GFixture()
			c := old.local.context
			for _, p := range []string{ref, local} {
				must(os.Mkdir(p, 0700))
				must(vc05GWrite(p, old, nil))
			}
			must(vc05IAdvance(ref, local, c, 4, nil))
			current := old
			current.floor = 4
			n := sha256.Sum256([]byte("fixture challenge 2"))
			prior := sha256.Sum256([]byte("fixture challenge 1"))
			reply := func(id byte, s vc05GState, challenge [32]byte) vc05JReply {
				seed := sha256.Sum256([]byte(fmt.Sprintf("public DQV05E fixture %d", id)))
				key := ed25519.NewKeyFromSeed(seed[:])
				msg, e := vc05JMessage(challenge, id, s)
				must(e)
				return vc05JReply{id, s, ed25519.Sign(key, msg)}
			}
			rs := []vc05JReply{reply(0, current, n), reply(1, current, n), reply(2, current, n)}
			var want error
			switch name {
			case "three":
			case "four":
				rs = append(rs, reply(3, current, n))
			case "one_stale":
				rs = append(rs, reply(3, old, n))
			case "two_only":
				rs = rs[:2]
				want = err05JQuorum
			case "split":
				rs[2] = reply(2, old, n)
				rs = append(rs, reply(3, old, n))
				want = err05JQuorum
			case "higher_dissent":
				high := current
				high.floor++
				rs = append(rs, reply(3, high, n))
				want = err05JBehind
			case "other_lock":
				x := current
				x.local.choice.value[0] ^= 1
				rs = append(rs, reply(3, x, n))
				want = err05JLock
			case "duplicate":
				rs[2] = rs[0]
				want = err05JInput
			case "damaged":
				rs[0].signature[0] ^= 1
				want = err05JInput
			case "wrong_context":
				x := current
				x.local.context.slot[0] ^= 1
				rs[1] = reply(1, x, n)
				want = err05JInput
			case "local_mismatch":
				must(vc05GWrite(local, old, nil))
				want = err05JLocal
			case "dual_restore", "old_challenge", "nonce_reuse_control", "lost_majority_control":
				for _, p := range []string{ref, local} {
					must(vc05GWrite(p, old, nil))
				}
				switch name {
				case "dual_restore":
					want = err05JBehind
				case "old_challenge", "nonce_reuse_control":
					for i := range rs {
						rs[i] = reply(byte(i), old, prior)
					}
					if name == "old_challenge" {
						want = err05JInput
					} else {
						n = prior
					}
				case "lost_majority_control":
					for i := range rs {
						rs[i] = reply(byte(i), old, n)
					}
				}
			}
			snapshot := func() [2]string {
				var out [2]string
				for i, p := range []string{ref, local} {
					raw, e := os.ReadFile(filepath.Join(p, "floor"))
					must(e)
					out[i] = string(raw)
				}
				return out
			}
			before := snapshot()
			for pass := 0; pass < 2; pass++ {
				if e := vc05JInspect(ref, local, c, n, rs); e != want {
					t.Fatalf("expected %v got %v", want, e)
				}
				if snapshot() != before {
					t.Fatal("inspection modified stores")
				}
				for i, j := 0, len(rs)-1; i < j; i, j = i+1, j-1 {
					rs[i], rs[j] = rs[j], rs[i]
				}
			}
			if name == "nonce_reuse_control" || name == "lost_majority_control" {
				t.Logf("LIMIT_CONFIRMED: %s accepted old pair", name)
			}
		})
	}
}
