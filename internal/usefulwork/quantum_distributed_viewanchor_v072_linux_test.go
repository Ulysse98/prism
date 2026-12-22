package usefulwork

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Dedicated trusted reference directory, always locked before local storage.
// Demo for an unchanged held lock only. No signing or automatic initialization.
var err05IDiverged = errors.New("reference behind local state or different held lock")
var err05IRetry = errors.New("retry exact reference floor first")
var err05IAlias = errors.New("stores must be distinct")

func vc05IAdvance(ref, local string, c vc05EContext, target uint64, afterRef func()) error {
	a, e := os.Open(ref)
	if e != nil {
		return e
	}
	defer a.Close()
	b, e := os.Open(local)
	if e != nil {
		return e
	}
	defer b.Close()
	ai, e := a.Stat()
	if e != nil {
		return e
	}
	bi, e := b.Stat()
	if e != nil {
		return e
	}
	if !ai.IsDir() || !bi.IsDir() || os.SameFile(ai, bi) {
		return err05IAlias
	}
	for _, f := range []*os.File{a, b} {
		for {
			e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if e != syscall.EINTR {
				break
			}
		}
		if e != nil {
			return e
		}
	}
	high, e := vc05GRead(ref, c)
	if e != nil {
		return e
	}
	low, e := vc05GRead(local, c)
	if e != nil {
		return e
	}
	if low.local != high.local || low.floor > high.floor {
		return err05IDiverged
	}
	if target < high.floor {
		return err05GBack
	}
	if low.floor < high.floor && target != high.floor {
		return err05IRetry
	}
	if e = vc05GAdvance(ref, c, target, nil); e != nil {
		return e
	}
	if afterRef != nil {
		afterRef()
	}
	if e = vc05GAdvance(local, c, target, nil); e != nil {
		return e
	}
	high.floor = target
	for _, p := range []string{ref, local} {
		got, e := vc05GRead(p, c)
		if e != nil {
			return e
		}
		if got != high {
			return err05IDiverged
		}
	}
	return nil
}

func TestDQV05IChild(t *testing.T) {
	if os.Getenv("DQV05I_CHILD") != "lab" {
		t.Skip("helper only")
	}
	e := vc05IAdvance("reference", "local", vc05GFixture().local.context, 4, func() { os.Exit(85) })
	t.Fatalf("unexpected return %v", e)
}

func TestDQV05IAnchor(t *testing.T) {
	for _, name := range []string{"advance", "local_restore", "reference_restore", "exit_between", "lock_mismatch", "missing_reference", "damaged_reference", "missing_local", "alias", "busy_reference", "busy_local", "both_restored_control"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			root := t.TempDir()
			ref, local := filepath.Join(root, "reference"), filepath.Join(root, "local")
			initState := vc05GFixture()
			c := initState.local.context
			for _, p := range []string{ref, local} {
				must(os.Mkdir(p, 0700))
				must(vc05GWrite(p, initState, nil))
			}
			advance := func(n uint64) error { return vc05IAdvance(ref, local, c, n, nil) }
			expect := func(r, l uint64) {
				t.Helper()
				for p, n := range map[string]uint64{ref: r, local: l} {
					got, e := vc05GRead(p, c)
					must(e)
					if got.floor != n || got.local != initState.local {
						t.Fatalf("expected %d, got %d or lock mismatch", n, got.floor)
					}
				}
			}
			reject := func(n uint64, want error) {
				t.Helper()
				if e := advance(n); !errors.Is(e, want) {
					t.Fatalf("want %v got %v", want, e)
				}
			}
			switch name {
			case "advance":
				must(advance(4))
				must(advance(4))
				reject(3, err05GBack)
				expect(4, 4)
			case "local_restore", "exit_between":
				if name == "local_restore" {
					must(advance(4))
					must(vc05GWrite(local, initState, nil))
				} else {
					exe, e := os.Executable()
					must(e)
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDQV05IChild$", "-test.count=1")
					cmd.Dir = root
					cmd.Env = append(os.Environ(), "DQV05I_CHILD=lab")
					out, e := cmd.CombinedOutput()
					var x *exec.ExitError
					if !errors.As(e, &x) || x.ExitCode() != 85 {
						t.Fatalf("child %v %s", e, out)
					}
				}
				expect(4, 2)
				reject(3, err05GBack)
				reject(5, err05IRetry)
				expect(4, 2)
				must(advance(4))
				expect(4, 4)
				must(advance(5))
				expect(5, 5)
			case "reference_restore":
				must(advance(4))
				must(vc05GWrite(ref, initState, nil))
				reject(3, err05IDiverged)
				reject(5, err05IDiverged)
				expect(2, 4)
			case "lock_mismatch":
				wrong := initState
				wrong.local.choice.value[0] ^= 1
				must(vc05GWrite(local, wrong, nil))
				reject(4, err05IDiverged)
				got, e := vc05GRead(local, c)
				must(e)
				if got != wrong {
					t.Fatal("overwrote lock")
				}
				got, e = vc05GRead(ref, c)
				must(e)
				if got != initState {
					t.Fatal("reference changed")
				}
			case "missing_reference", "missing_local", "damaged_reference":
				p, other := ref, local
				if name == "missing_local" {
					p, other = local, ref
				}
				file := filepath.Join(p, "floor")
				if name == "damaged_reference" {
					must(os.WriteFile(file, []byte("broken"), 0600))
					reject(4, err05GState)
					if _, e := vc05GRead(p, c); !errors.Is(e, err05GState) {
						t.Fatal("damage silently repaired")
					}
				} else {
					must(os.Remove(file))
					reject(4, os.ErrNotExist)
					if _, e := os.Lstat(file); !os.IsNotExist(e) {
						t.Fatal("missing record recreated")
					}
				}
				got, e := vc05GRead(other, c)
				must(e)
				if got != initState {
					t.Fatal("other store changed")
				}
			case "alias":
				if !errors.Is(vc05IAdvance(ref, ref, c, 4, nil), err05IAlias) {
					t.Fatal("alias accepted")
				}
				expect(2, 2)
			case "busy_reference", "busy_local":
				dir := ref
				if name == "busy_local" {
					dir = local
				}
				f, e := os.Open(dir)
				must(e)
				defer f.Close()
				must(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
				reject(4, syscall.EWOULDBLOCK)
				expect(2, 2)
				must(syscall.Flock(int(f.Fd()), syscall.LOCK_UN))
				must(advance(4))
				expect(4, 4)
			case "both_restored_control":
				must(advance(4))
				expect(4, 4)
				for _, p := range []string{ref, local} {
					must(vc05GWrite(p, initState, nil))
				}
				must(advance(3))
				expect(3, 3)
				t.Log("LIMIT_CONFIRMED: both old records allowed 3 after 4")
			}
		})
	}
}
