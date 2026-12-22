package usefulwork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// All cooperating writers open the same trusted directory separately.
// A lock on the floor file itself would follow the old inode after rename.
func vc05HAdvance(dir string, c vc05EContext, target uint64, nonblock bool, hook func(string)) error {
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	flags := syscall.LOCK_EX
	if nonblock {
		flags |= syscall.LOCK_NB
	}
	for {
		e = syscall.Flock(int(d.Fd()), flags)
		if e != syscall.EINTR {
			break
		}
	}
	if e != nil {
		return e
	}
	return vc05GAdvance(dir, c, target, hook)
}

func TestDQV05HWorker(t *testing.T) {
	mode := os.Getenv("DQV05H_MODE")
	if mode == "" {
		t.Skip("helper only")
	}
	target, e := strconv.ParseUint(os.Getenv("DQV05H_TARGET"), 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	c := vc05GFixture().local.context
	e = vc05HAdvance("store", c, target, mode == "probe", func(phase string) {
		if mode == phase {
			os.Exit(81)
		}
	})
	switch {
	case e == nil:
		os.Exit(82)
	case errors.Is(e, err05GBack):
		os.Exit(83)
	case mode == "probe" && errors.Is(e, syscall.EWOULDBLOCK):
		os.Exit(84)
	default:
		t.Fatal(e)
	}
}

func TestDQV05HWriters(t *testing.T) {
	for _, name := range []string{"unguarded_control", "before_rename", "after_rename", "after_sync", "exit_before", "exit_after", "mixed_targets", "same_target", "rollback_control"} {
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
			exe, e := os.Executable()
			must(e)
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			type outcome struct {
				target uint64
				code   int
				detail string
			}
			run := func(mode string, target uint64) outcome {
				cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDQV05HWorker$", "-test.count=1")
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "DQV05H_MODE="+mode, "DQV05H_TARGET="+strconv.FormatUint(target, 10))
				out, err := cmd.CombinedOutput()
				var x *exec.ExitError
				if !errors.As(err, &x) {
					return outcome{target, -1, fmt.Sprintf("%v %s", err, out)}
				}
				return outcome{target, x.ExitCode(), string(out)}
			}
			expectCode := func(mode string, target uint64, code int) {
				t.Helper()
				r := run(mode, target)
				if r.code != code {
					t.Fatalf("expected %d, got %+v", code, r)
				}
			}
			expect := func(n uint64) {
				t.Helper()
				got, e := vc05GRead(dir, c)
				must(e)
				if got.floor != n || got.local != initial.local {
					t.Fatalf("expected floor %d and initial lock, got %+v", n, got)
				}
			}
			switch name {
			case "unguarded_control":
				// One writer bypasses the common lock and publishes a stale snapshot.
				must(vc05GAdvance(dir, c, 3, func(phase string) {
					if phase == "before_rename" {
						expectCode("normal", 4, 82)
						expect(4)
					}
				}))
				expect(3)
				t.Log("LIMIT_CONFIRMED: bypassing writer overwrote 4 with 3")
			case "before_rename", "after_rename", "after_sync":
				probed := false
				must(vc05HAdvance(dir, c, 4, true, func(phase string) {
					if phase == name {
						probed = true
						expectCode("probe", 3, 84)
					}
				}))
				if !probed {
					t.Fatal("missing contention probe")
				}
				expect(4)
				expectCode("probe", 3, 83)
				expect(4)
				expectCode("probe", 5, 82)
				expect(5)
			case "exit_before", "exit_after":
				if name == "exit_before" {
					expectCode("before_rename", 4, 81)
					expect(2)
				} else {
					expectCode("after_rename", 4, 81)
					expect(4)
					expectCode("probe", 3, 83)
				}
				expectCode("probe", 4, 82)
				expect(4)
				expectCode("probe", 5, 82)
				expect(5)
			case "mixed_targets", "same_target":
				targets := []uint64{3, 8, 4, 7, 5, 6}
				if name == "same_target" {
					targets = []uint64{8, 8, 8, 8}
				}
				ch := make(chan outcome, len(targets))
				gate := make(chan struct{})
				for _, n := range targets {
					go func(v uint64) { <-gate; ch <- run("normal", v) }(n)
				}
				close(gate)
				var results []outcome
				for range targets {
					results = append(results, <-ch)
				}
				for _, r := range results {
					if r.code != 82 && !(r.target < 8 && r.code == 83) {
						t.Fatalf("bad worker %+v", r)
					}
				}
				expect(8)
				expectCode("probe", 7, 83)
				expect(8)
			case "rollback_control":
				expectCode("normal", 4, 82)
				expect(4)
				must(vc05GWrite(dir, initial, nil))
				expect(2)
				expectCode("normal", 3, 82)
				expect(3)
				t.Log("LIMIT_CONFIRMED: restored old state still allowed 3 after 4")
			}
		})
	}
}
