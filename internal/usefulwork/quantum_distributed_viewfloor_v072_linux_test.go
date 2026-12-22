package usefulwork

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Offline lab. Exclusive writer and private directory. No signing or unlocking.
type vc05GState struct {
	floor uint64
	local vc05FSnapshot
}

var err05GState = errors.New("invalid floor or local lock")
var err05GBack = errors.New("view regression")

func (s vc05GState) encode() ([]byte, error) {
	l := s.local
	if s.floor < 2 || !l.held || l.choice.view == 0 || l.choice.view >= s.floor {
		return nil, err05GState
	}
	b := binary.BigEndian.AppendUint64(l.context.prefix("HELD-FLOOR-v1"), s.floor)
	b = binary.BigEndian.AppendUint64(b, l.choice.view)
	b = append(b, l.choice.value[:]...)
	sum := sha256.Sum256(b)
	return append(b, sum[:]...), nil
}
func vc05GRead(dir string, c vc05EContext) (vc05GState, error) {
	var zero vc05GState
	p := filepath.Join(dir, "floor")
	pre := c.prefix("HELD-FLOOR-v1")
	fi, e := os.Lstat(p)
	if e != nil {
		return zero, e
	}
	if !fi.Mode().IsRegular() || fi.Size() != int64(len(pre)+80) {
		return zero, err05GState
	}
	data, e := os.ReadFile(p)
	if e != nil {
		return zero, e
	}
	if len(data) != len(pre)+80 || !bytes.HasPrefix(data, pre) {
		return zero, err05GState
	}
	b := data[len(pre):]
	s := vc05GState{floor: binary.BigEndian.Uint64(b), local: vc05FSnapshot{context: c, held: true}}
	s.local.choice.view = binary.BigEndian.Uint64(b[8:])
	copy(s.local.choice.value[:], b[16:48])
	expected, e := s.encode()
	if e != nil || !bytes.Equal(expected, data) {
		return zero, err05GState
	}
	return s, nil
}
func vc05GWrite(dir string, s vc05GState, hook func(string)) error {
	data, e := s.encode()
	if e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	f, e := os.CreateTemp(dir, ".pending-")
	if e != nil {
		return e
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if hook != nil {
		hook("before_rename")
	}
	if e = os.Rename(tmp, filepath.Join(dir, "floor")); e != nil {
		return e
	}
	if hook != nil {
		hook("after_rename")
	}
	if e = d.Sync(); e != nil {
		return e
	}
	if hook != nil {
		hook("after_sync")
	}
	return nil
}
func vc05GAdvance(dir string, c vc05EContext, target uint64, hook func(string)) error {
	s, e := vc05GRead(dir, c)
	if e != nil {
		return e
	}
	if target < s.floor {
		return err05GBack
	}
	// Retry the directory sync even after an interrupted rename.
	if target == s.floor {
		d, e := os.Open(dir)
		if e != nil {
			return e
		}
		defer d.Close()
		return d.Sync()
	}
	s.floor = target
	return vc05GWrite(dir, s, hook)
}
func vc05GFixture() vc05GState {
	c := vc05EContext{slot: sha256.Sum256([]byte("test chain/epoch/job"))}
	for i := range c.keys {
		seed := sha256.Sum256([]byte(fmt.Sprintf("public DQV05E fixture %d", i)))
		copy(c.keys[i][:], ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey))
	}
	return vc05GState{2, vc05FSnapshot{c, true, vc05EChoice{1, sha256.Sum256([]byte("A"))}}}
}
func TestDQV05GChild(t *testing.T) {
	phase := os.Getenv("DQV05G_PHASE")
	if phase == "" {
		t.Skip("helper only")
	}
	e := vc05GAdvance("store", vc05GFixture().local.context, 3, func(p string) {
		if phase == p {
			os.Exit(78)
		}
	})
	t.Fatalf("unreached stop %q: %v", phase, e)
}
func TestDQV05GFloor(t *testing.T) {
	for _, name := range []string{"before_rename", "after_rename", "after_sync", "retry", "regression", "wrong_slot", "wrong_committee", "damaged", "truncated", "missing", "symlink", "rollback_control"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			root := t.TempDir()
			dir := filepath.Join(root, "store")
			must(os.Mkdir(dir, 0700))
			initial := vc05GFixture()
			c := initial.local.context
			must(vc05GWrite(dir, initial, nil))
			path := filepath.Join(dir, "floor")
			raw := func() []byte { b, e := os.ReadFile(path); must(e); return b }
			old := raw()
			expect := func(n uint64) {
				t.Helper()
				got, e := vc05GRead(dir, c)
				must(e)
				if got.floor != n || got.local != initial.local {
					t.Fatalf("floor %d, expected %d; lock preserved=%v", got.floor, n, got.local == initial.local)
				}
			}
			expect(2)
			switch name {
			case "before_rename", "after_rename", "after_sync":
				exe, e := os.Executable()
				must(e)
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDQV05GChild$", "-test.count=1")
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "DQV05G_PHASE="+name)
				out, e := cmd.CombinedOutput()
				var x *exec.ExitError
				if !errors.As(e, &x) || x.ExitCode() != 78 {
					t.Fatalf("child %s: %v %s", name, e, out)
				}
				if name == "before_rename" {
					expect(2)
				} else {
					expect(3)
				}
				must(vc05GAdvance(dir, c, 3, nil))
				expect(3)
				if !errors.Is(vc05GAdvance(dir, c, 2, nil), err05GBack) {
					t.Fatal("regression accepted")
				}
				expect(3)
			case "retry", "regression":
				must(vc05GAdvance(dir, c, 3, nil))
				before := raw()
				if name == "retry" {
					must(vc05GAdvance(dir, c, 3, nil))
				} else if !errors.Is(vc05GAdvance(dir, c, 2, nil), err05GBack) {
					t.Fatal("regression accepted")
				}
				if !bytes.Equal(before, raw()) {
					t.Fatal("record changed")
				}
				expect(3)
			case "rollback_control":
				must(vc05GAdvance(dir, c, 3, nil))
				expect(3)
				must(os.WriteFile(path, old, 0600))
				expect(2)
				t.Log("LIMIT_CONFIRMED: valid old record restored floor 2 after 3")
			case "missing":
				must(os.Remove(path))
				if !errors.Is(vc05GAdvance(dir, c, 3, nil), os.ErrNotExist) {
					t.Fatal("missing record accepted")
				}
				if _, e := os.Lstat(path); !os.IsNotExist(e) {
					t.Fatal("silent reinitialization")
				}
			default:
				ctx := c
				switch name {
				case "wrong_slot":
					ctx.slot[0] ^= 1
				case "wrong_committee":
					ctx.keys[1], ctx.keys[2] = ctx.keys[2], ctx.keys[1]
				case "damaged":
					old[len(old)-1] ^= 1
					must(os.WriteFile(path, old, 0600))
				case "truncated":
					must(os.WriteFile(path, old[:12], 0600))
				case "symlink":
					must(os.Rename(path, path+".saved"))
					must(os.Symlink("floor.saved", path))
				}
				before := raw()
				if !errors.Is(vc05GAdvance(dir, ctx, 3, nil), err05GState) {
					t.Fatal("invalid record accepted")
				}
				if !bytes.Equal(before, raw()) {
					t.Fatal("record changed on refusal")
				}
				if name == "symlink" {
					fi, e := os.Lstat(path)
					must(e)
					if fi.Mode()&os.ModeSymlink == 0 {
						t.Fatal("link replaced")
					}
				}
			}
		})
	}
}
