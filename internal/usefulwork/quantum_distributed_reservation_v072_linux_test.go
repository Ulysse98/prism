package usefulwork

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Lab only. Trusted directory outside the local signer's rollback domain.
var errDQV02DDenied = errors.New("shared reservation conflict")

func dqv02DReserve(reg string, pub ed25519.PublicKey, slot dqvSlotV072, d [32]byte) error {
	dir, err := os.Open(reg)
	if err != nil {
		return err
	}
	defer dir.Close()
	name := fmt.Sprintf("%x-%016x-%x", []byte(pub), slot.Epoch, slot.Scope)
	path := filepath.Join(reg, name)
	// Bind the value to its context and detect accidental corruption.
	record := sha256.Sum256(dqvMessageV072(pub, slot, d))
	data := append(append([]byte{}, d[:]...), record[:]...)
	if err := dqvPublishV072(reg, name, data); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != 64 {
		return errors.New("invalid registry entry")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(got) != 64 {
		return errors.New("short registry entry")
	}
	var stored [32]byte
	copy(stored[:], got[:32])
	check := sha256.Sum256(dqvMessageV072(pub, slot, stored))
	if !bytes.Equal(check[:], got[32:]) {
		return errors.New("corrupt registry entry")
	}
	if stored != d {
		return errDQV02DDenied
	}
	return dir.Sync()
}

func TestDQV02DReservation(t *testing.T) {
	seed := sha256.Sum256([]byte("lab DQV02D fixture only"))
	key := ed25519.NewKeyFromSeed(seed[:])
	pub := key.Public().(ed25519.PublicKey)
	slot := dqvSlotV072{Epoch: 1, Scope: sha256.Sum256([]byte("chain/job/instance"))}
	a, b := sha256.Sum256([]byte("A")), sha256.Sum256([]byte("B"))
	for _, scenario := range []string{"rollback", "split", "race", "unavailable", "pending", "corrupt", "independent_slots"} {
		t.Run(scenario, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			live := filepath.Join(dir, "live")
			snapshot := filepath.Join(dir, "snapshot")
			reg := filepath.Join(dir, "authority")
			must(os.Mkdir(reg, 0700))
			must(dqvInitV072(live, pub))
			copyStore := func() {
				must(os.Mkdir(snapshot, 0700))
				entries, err := os.ReadDir(live)
				must(err)
				if len(entries) == 0 {
					t.Fatal("empty fixture")
				}
				for _, entry := range entries {
					info, err := entry.Info()
					must(err)
					if !info.Mode().IsRegular() {
						t.Fatalf("unexpected store entry %s", entry.Name())
					}
					data, err := os.ReadFile(filepath.Join(live, entry.Name()))
					must(err)
					must(os.WriteFile(filepath.Join(snapshot, entry.Name()), data, info.Mode().Perm()))
				}
			}

			copyStore()
			sign := func(path string, s dqvSlotV072, d [32]byte) ([]byte, error) {
				if err := dqv02DReserve(reg, pub, s, d); err != nil {
					return nil, err
				}
				return dqvSignV072(path, key, s, d)
			}
			accept := func(path string, s dqvSlotV072, d [32]byte) []byte {
				t.Helper()
				sig, e := sign(path, s, d)
				must(e)
				if !ed25519.Verify(pub, dqvMessageV072(pub, s, d), sig) {
					t.Fatal("invalid signature")
				}
				return sig
			}
			deny := func(path string, d [32]byte, conflict bool) {
				t.Helper()
				sig, e := sign(path, slot, d)
				if len(sig) != 0 || e == nil || errors.Is(e, errDQV02DDenied) != conflict {
					t.Fatalf("unexpected refusal: %v len=%d", e, len(sig))
				}
			}
			switch scenario {
			case "rollback", "split":
				first := accept(live, slot, a)
				target := snapshot
				if scenario == "rollback" {
					must(os.Rename(live, filepath.Join(dir, "old")))
					must(os.Rename(snapshot, live))
					target = live
				}
				deny(target, b, true)
				if !bytes.Equal(first, accept(target, slot, a)) {
					t.Fatal("replay changed")
				}
			case "race":
				type result struct {
					d   [32]byte
					sig []byte
					e   error
				}
				ch := make(chan result, 2)
				gate := make(chan struct{})
				worker := func(path string, d [32]byte) { <-gate; sig, e := sign(path, slot, d); ch <- result{d, sig, e} }
				go worker(live, a)
				go worker(snapshot, b)
				close(gate)
				x, y := <-ch, <-ch
				if x.e != nil {
					x, y = y, x
				}
				must(x.e)
				if !ed25519.Verify(pub, dqvMessageV072(pub, slot, x.d), x.sig) || !errors.Is(y.e, errDQV02DDenied) || len(y.sig) != 0 {
					t.Fatal("expected one winner and one denial")
				}
				deny(snapshot, y.d, true)
			case "pending":
				must(dqv02DReserve(reg, pub, slot, a))
				deny(snapshot, b, true)
				accept(live, slot, a)
			case "unavailable":
				accept(live, slot, a)
				must(os.Rename(reg, reg+".offline"))
				deny(live, a, false)
				deny(snapshot, b, false)
				must(os.Rename(reg+".offline", reg))
				deny(snapshot, b, true)
				accept(snapshot, slot, a)
			case "corrupt":
				accept(live, slot, a)
				entries, e := os.ReadDir(reg)
				must(e)
				if len(entries) != 1 {
					t.Fatal("expected one reservation")
				}
				must(os.WriteFile(filepath.Join(reg, entries[0].Name()), make([]byte, 64), 0600))
				deny(snapshot, a, false)
				deny(snapshot, b, false)
			case "independent_slots":
				accept(live, slot, a)
				other := slot
				other.Epoch++
				accept(live, other, b)
				other = slot
				other.Scope[0] ^= 1
				accept(live, other, b)
				deny(snapshot, b, true)
			}
		})
	}
}

// The child exits immediately after a successful reservation, before signing.
func TestDQV02EChild(t *testing.T) {
	if os.Getenv("PRISM_DQV02E_CHILD") != "reserve" {
		t.Skip("helper only")
	}
	key, slot, a, _ := dqv02EFixture()
	if err := dqv02DReserve(os.Getenv("PRISM_DQV02E_REG"), key.Public().(ed25519.PublicKey), slot, a); err != nil {
		t.Fatal(err)
	}
	os.Exit(73)
}

func dqv02EFixture() (ed25519.PrivateKey, dqvSlotV072, [32]byte, [32]byte) {
	seed := sha256.Sum256([]byte("lab DQV02E public fixture only"))
	return ed25519.NewKeyFromSeed(seed[:]), dqvSlotV072{Epoch: 7, Scope: sha256.Sum256([]byte("DQV02E/job"))}, sha256.Sum256([]byte("A")), sha256.Sum256([]byte("B"))
}

func TestDQV02ERecovery(t *testing.T) {
	key, slot, a, b := dqv02EFixture()
	pub := key.Public().(ed25519.PublicKey)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	reg := filepath.Join(dir, "registry")
	must(os.Mkdir(reg, 0700))
	live := filepath.Join(dir, "live")
	fresh := filepath.Join(dir, "fresh")
	must(dqvInitV072(live, pub))
	must(dqvInitV072(fresh, pub))
	exe, err := os.Executable()
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDQV02EChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), "PRISM_DQV02E_CHILD=reserve", "PRISM_DQV02E_REG="+reg)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 73 {
		t.Fatalf("child: %v %s", err, out)
	}
	sign := func(path string, d [32]byte) ([]byte, error) {
		if e := dqv02DReserve(reg, pub, slot, d); e != nil {
			return nil, e
		}
		return dqvSignV072(path, key, slot, d)
	}
	rejectB := func() {
		t.Helper()
		sig, e := sign(fresh, b)
		if !errors.Is(e, errDQV02DDenied) || len(sig) != 0 {
			t.Fatalf("B should be refused: %v len=%d", e, len(sig))
		}
	}
	rejectB()
	sig, e := sign(live, a)
	must(e)
	if !ed25519.Verify(pub, dqvMessageV072(pub, slot, a), sig) {
		t.Fatal("invalid A")
	}
	rejectB()
	t.Log("RECOVERY_CONFIRMED: B denied before and after retry A")
	// Negative control in t.TempDir only. Simulate loss of the authority history.
	must(os.Rename(reg, reg+".saved"))
	must(os.Mkdir(reg, 0700))
	second, e := sign(fresh, b)
	must(e)
	if !ed25519.Verify(pub, dqvMessageV072(pub, slot, b), second) {
		t.Fatal("invalid B")
	}
	t.Log("LIMIT_CONFIRMED: fresh signer and empty replacement registry allowed B after A")
}

func TestDQV03AWitness(t *testing.T) {
	for _, scenario := range []string{"registry_loss", "witness_offline", "registry_offline", "witness_damage", "witness_loss_conflict", "both_lost_control"} {
		t.Run(scenario, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			key, slot, a, b := dqv02EFixture()
			pub := key.Public().(ed25519.PublicKey)
			root := t.TempDir()
			w, r := filepath.Join(root, "witness"), filepath.Join(root, "registry")
			x, y := filepath.Join(root, "original"), filepath.Join(root, "fresh")
			must(os.Mkdir(w, 0700))
			must(os.Mkdir(r, 0700))
			must(dqvInitV072(x, pub))
			must(dqvInitV072(y, pub))
			reset := func(p string) { must(os.Rename(p, p+".old")); must(os.Mkdir(p, 0700)) }
			sign := func(p string, d [32]byte) ([]byte, error) {
				if e := dqv02DReserve(w, pub, slot, d); e != nil {
					return nil, fmt.Errorf("witness: %w", e)
				}
				if e := dqv02DReserve(r, pub, slot, d); e != nil {
					return nil, fmt.Errorf("registry: %w", e)
				}
				return dqvSignV072(p, key, slot, d)
			}
			accept := func(p string, d [32]byte) []byte {
				t.Helper()
				sig, e := sign(p, d)
				must(e)
				if !ed25519.Verify(pub, dqvMessageV072(pub, slot, d), sig) {
					t.Fatal("invalid signature")
				}
				return sig
			}
			deny := func(d [32]byte, which string, cause error) {
				t.Helper()
				sig, e := sign(y, d)
				if len(sig) != 0 || e == nil || !bytes.HasPrefix([]byte(e.Error()), []byte(which+": ")) ||
					(cause != nil && !errors.Is(e, cause)) || (cause == nil && e.Error() != "witness: corrupt registry entry") {
					t.Fatalf("expected refusal by %s, got %v, sig length %d", which, e, len(sig))
				}
			}
			if scenario == "registry_offline" {
				must(os.Rename(r, r+".down"))
				deny(a, "registry", os.ErrNotExist)
				must(os.Rename(r+".down", r))
				deny(b, "witness", errDQV02DDenied)
				accept(y, a)
				return
			}
			first := accept(x, a)
			switch scenario {
			case "registry_loss":
				reset(r)
				deny(b, "witness", errDQV02DDenied)
				entries, e := os.ReadDir(r)
				must(e)
				if len(entries) != 0 {
					t.Fatal("rejected B modified replacement registry")
				}
			case "witness_offline":
				must(os.Rename(w, w+".down"))
				deny(a, "witness", os.ErrNotExist)
				deny(b, "witness", os.ErrNotExist)
				must(os.Rename(w+".down", w))
			case "witness_damage":
				entries, e := os.ReadDir(w)
				must(e)
				if len(entries) != 1 {
					t.Fatal("missing reservation")
				}
				must(os.WriteFile(filepath.Join(w, entries[0].Name()), make([]byte, 64), 0600))
				deny(a, "witness", nil)
				deny(b, "witness", nil)
				return
			case "witness_loss_conflict":
				reset(w)
				deny(b, "registry", errDQV02DDenied)
				deny(a, "witness", errDQV02DDenied)
				t.Log("HALT_CONFIRMED: divergent stores block both values")
				return
			case "both_lost_control":
				reset(w)
				reset(r)
				accept(y, b)
				t.Log("LIMIT_CONFIRMED: fresh signer and both histories lost permit B after A")
				return
			}
			if !bytes.Equal(first, accept(y, a)) {
				t.Fatal("retry changed signature")
			}
			deny(b, "witness", errDQV02DDenied)
		})
	}
}

// Offline recovery only, under exclusive operator control, for a known used slot.
var err03BEmpty = errors.New("no surviving record")
var err03BDiverged = errors.New("divergent records")
var err03BInvalid = errors.New("invalid record")

func dqv03BRead(dir string, pub ed25519.PublicKey, s dqvSlotV072) (d [32]byte, found bool, err error) {
	info, e := os.Lstat(dir)
	if e != nil {
		return d, false, e
	}
	if !info.IsDir() {
		return d, false, err03BInvalid
	}
	p := filepath.Join(dir, fmt.Sprintf("%x-%016x-%x", []byte(pub), s.Epoch, s.Scope))
	fi, e := os.Lstat(p)
	if errors.Is(e, os.ErrNotExist) {
		return d, false, nil
	}
	if e != nil {
		return d, false, e
	}
	if !fi.Mode().IsRegular() || fi.Size() != 64 {
		return d, false, err03BInvalid
	}
	data, e := os.ReadFile(p)
	if e != nil {
		return d, false, e
	}
	if len(data) != 64 {
		return d, false, err03BInvalid
	}
	copy(d[:], data[:32])
	check := sha256.Sum256(dqvMessageV072(pub, s, d))
	if !bytes.Equal(check[:], data[32:]) {
		return d, false, err03BInvalid
	}
	return d, true, nil
}

func dqv03BRecover(w, r string, pub ed25519.PublicKey, s dqvSlotV072, want [32]byte) error {
	a, wa, e := dqv03BRead(w, pub, s)
	if e != nil {
		return e
	}
	b, rb, e := dqv03BRead(r, pub, s)
	if e != nil {
		return e
	}
	if !wa && !rb {
		return err03BEmpty
	}
	if wa && rb && a != b {
		return err03BDiverged
	}
	if (wa && a != want) || (rb && b != want) {
		return errDQV02DDenied
	}
	for _, p := range []string{w, r} {
		if e := dqv02DReserve(p, pub, s, want); e != nil {
			return e
		}
	}
	return nil
}

func TestDQV03BRecovery(t *testing.T) {
	for _, name := range []string{"witness_empty", "registry_empty", "agree", "divergent", "both_empty", "damaged", "offline"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			key, s, a, b := dqv02EFixture()
			pub := key.Public().(ed25519.PublicKey)
			root := t.TempDir()
			w, r := filepath.Join(root, "w"), filepath.Join(root, "r")
			x, y := filepath.Join(root, "x"), filepath.Join(root, "y")
			for _, p := range []string{w, r} {
				must(os.Mkdir(p, 0700))
				must(dqv02DReserve(p, pub, s, a))
			}
			must(dqvInitV072(x, pub))
			must(dqvInitV072(y, pub))
			first, e := dqvSignV072(x, key, s, a)
			must(e)
			if !ed25519.Verify(pub, dqvMessageV072(pub, s, a), first) {
				t.Fatal("bad fixture")
			}
			reset := func(p string) { must(os.Rename(p, p+".old")); must(os.Mkdir(p, 0700)) }
			var halt error
			switch name {
			case "witness_empty":
				reset(w)
			case "registry_empty":
				reset(r)
			case "divergent":
				reset(w)
				must(dqv02DReserve(w, pub, s, b))
				halt = err03BDiverged
			case "both_empty":
				reset(w)
				reset(r)
				halt = err03BEmpty
			case "offline":
				reset(w)
				must(os.Rename(r, r+".down"))
				halt = os.ErrNotExist
			case "damaged":
				reset(w)
				entries, e := os.ReadDir(r)
				must(e)
				if len(entries) != 1 {
					t.Fatal("fixture count")
				}
				must(os.WriteFile(filepath.Join(r, entries[0].Name()), make([]byte, 64), 0600))
				halt = err03BInvalid
			}
			snapshot := func() string {
				var out bytes.Buffer
				for _, p := range []string{w, r} {
					fmt.Fprintf(&out, "%s/", p)
					files, e := os.ReadDir(p)
					if errors.Is(e, os.ErrNotExist) {
						out.WriteString("missing")
						continue
					}
					must(e)
					for _, f := range files {
						data, e := os.ReadFile(filepath.Join(p, f.Name()))
						must(e)
						fmt.Fprintf(&out, "%q=%x", f.Name(), data)
					}
				}
				return out.String()
			}
			sign := func(d [32]byte) ([]byte, error) {
				if e := dqv03BRecover(w, r, pub, s, d); e != nil {
					return nil, e
				}
				return dqvSignV072(y, key, s, d)
			}
			deny := func(d [32]byte, cause error) {
				t.Helper()
				before := snapshot()
				sig, e := sign(d)
				if !errors.Is(e, cause) || len(sig) != 0 || snapshot() != before {
					t.Fatalf("expected unchanged refusal %v, got %v len=%d", cause, e, len(sig))
				}
			}
			if halt != nil {
				deny(b, halt)
				deny(a, halt)
				return
			}
			deny(b, errDQV02DDenied)
			for i := 0; i < 2; i++ {
				sig, e := sign(a)
				must(e)
				if !bytes.Equal(sig, first) {
					t.Fatal("changed retry")
				}
				for _, p := range []string{w, r} {
					got, ok, e := dqv03BRead(p, pub, s)
					must(e)
					if !ok || got != a {
						t.Fatal("missing or wrong recovered value")
					}
				}
				deny(b, errDQV02DDenied)
			}
		})
	}
}

// Recovery-only path. The pin is provisioned out of band before data loss.
var err03CProof = errors.New("missing or invalid prior signature")
var err03CPin = errors.New("missing or mismatched trusted checkpoint")

func dqv03CRestore(w, r string, pub ed25519.PublicKey, s dqvSlotV072, d [32]byte, sig []byte, pin *[32]byte) error {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize ||
		!ed25519.Verify(pub, dqvMessageV072(pub, s, d), sig) {
		return err03CProof
	}
	if pin == nil || sha256.Sum256(sig) != *pin {
		return err03CPin
	}
	x, wx, e := dqv03BRead(w, pub, s)
	if e != nil {
		return e
	}
	y, ry, e := dqv03BRead(r, pub, s)
	if e != nil {
		return e
	}
	if (wx && x != d) || (ry && y != d) {
		return err03BDiverged
	}
	if !wx && !ry {
		if e := dqv02DReserve(w, pub, s, d); e != nil {
			return e
		}
	}
	return dqv03BRecover(w, r, pub, s, d)
}

func TestDQV03CReceipt(t *testing.T) {
	for _, name := range []string{"double_loss", "partial_retry", "missing_proof", "damaged_proof", "wrong_value", "wrong_epoch", "wrong_scope", "wrong_key", "no_pin", "other_valid_signature", "conflict", "offline"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			key, s, a, b := dqv02EFixture()
			pub := key.Public().(ed25519.PublicKey)
			root := t.TempDir()
			w, r, old := filepath.Join(root, "w"), filepath.Join(root, "r"), filepath.Join(root, "old")
			must(dqvInitV072(old, pub))
			for _, p := range []string{w, r} {
				must(os.Mkdir(p, 0700))
				must(dqv02DReserve(p, pub, s, a))
			}
			original, e := dqvSignV072(old, key, s, a)
			must(e)
			checkpoint := sha256.Sum256(original)
			for _, p := range []string{w, r} {
				must(os.Rename(p, p+".lost"))
				must(os.Mkdir(p, 0700))
			}
			sig := append([]byte(nil), original...)
			pin := &checkpoint
			d := a
			var want error
			switch name {
			case "double_loss":
				if !errors.Is(dqv03BRecover(w, r, pub, s, a), err03BEmpty) {
					t.Fatal("expected 03B halt")
				}
			case "partial_retry":
				must(dqv02DReserve(w, pub, s, a))
			case "missing_proof":
				sig = nil
				want = err03CProof
			case "damaged_proof":
				sig[0] ^= 1
				want = err03CProof
			case "wrong_value":
				d = b
				want = err03CProof
			case "wrong_epoch":
				s.Epoch++
				want = err03CProof
			case "wrong_scope":
				s.Scope[0] ^= 1
				want = err03CProof
			case "wrong_key":
				seed := sha256.Sum256([]byte("other public fixture"))
				pub = ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
				want = err03CProof
			case "no_pin":
				pin = nil
				want = err03CPin
			case "other_valid_signature":
				d = b
				sig = ed25519.Sign(key, dqvMessageV072(pub, s, b))
				want = err03CPin
			case "conflict":
				must(dqv02DReserve(r, pub, s, b))
				want = err03BDiverged
			case "offline":
				must(os.Rename(r, r+".down"))
				want = os.ErrNotExist
			}
			snapshot := func() string {
				var out bytes.Buffer
				for _, p := range []string{w, r} {
					fmt.Fprintf(&out, "%s/", p)
					files, e := os.ReadDir(p)
					if errors.Is(e, os.ErrNotExist) {
						out.WriteString("missing")
						continue
					}
					must(e)
					for _, f := range files {
						data, e := os.ReadFile(filepath.Join(p, f.Name()))
						must(e)
						fmt.Fprintf(&out, "%q=%x", f.Name(), data)
					}
				}
				return out.String()
			}
			before := snapshot()
			e = dqv03CRestore(w, r, pub, s, d, sig, pin)
			if want != nil {
				if !errors.Is(e, want) || snapshot() != before {
					t.Fatalf("expected unchanged refusal %v, got %v", want, e)
				}
				return
			}
			must(e)
			after := snapshot()
			must(dqv03CRestore(w, r, pub, s, d, sig, pin))
			if !errors.Is(dqv03BRecover(w, r, pub, s, b), errDQV02DDenied) {
				t.Fatal("B not rejected")
			}
			if snapshot() != after {
				t.Fatal("retry or conflict changed records")
			}
			for _, p := range []string{w, r} {
				stored, found, e := dqv03BRead(p, pub, s)
				must(e)
				if !found || stored != a {
					t.Fatal("A not restored")
				}
			}
		})
	}
}

// A dedicated checkpoint directory uses the existing immutable record format.
func dqv03DPin(dir string, pub ed25519.PublicKey, s dqvSlotV072, d [32]byte, sig []byte) error {
	if !ed25519.Verify(pub, dqvMessageV072(pub, s, d), sig) {
		return err03CProof
	}
	return dqv02DReserve(dir, pub, s, sha256.Sum256(sig))
}

func TestDQV03DWriter(t *testing.T) {
	if os.Getenv("DQV03D_WRITER") != "fixture" {
		t.Skip("helper only")
	}
	key, s, a, _ := dqv02EFixture()
	sig := ed25519.Sign(key, dqvMessageV072(key.Public().(ed25519.PublicKey), s, a))
	dir, e := filepath.Abs("anchor")
	if e != nil {
		t.Fatal(e)
	}
	if e := dqv03DPin(dir, key.Public().(ed25519.PublicKey), s, a, sig); e != nil {
		t.Fatal(e)
	}
	os.Exit(74)
}

func TestDQV03DDisk(t *testing.T) {
	for _, name := range []string{"writer_exit", "same_retry", "conflicting_pin", "missing", "truncated", "damaged", "other_slot", "valid_B", "replacement_control"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			key, s, a, b := dqv02EFixture()
			pub := key.Public().(ed25519.PublicKey)
			root := t.TempDir()
			pin, w, r := filepath.Join(root, "anchor"), filepath.Join(root, "w"), filepath.Join(root, "r")
			for _, p := range []string{pin, w, r} {
				must(os.Mkdir(p, 0700))
			}
			sigA := ed25519.Sign(key, dqvMessageV072(pub, s, a))
			sigB := ed25519.Sign(key, dqvMessageV072(pub, s, b))
			exe, e := os.Executable()
			must(e)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDQV03DWriter$", "-test.count=1")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "DQV03D_WRITER=fixture")
			out, e := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 74 {
				t.Fatalf("writer: %v %s", e, out)
			}
			entries, e := os.ReadDir(pin)
			must(e)
			if len(entries) != 1 {
				t.Fatal("expected one persisted checkpoint")
			}
			path := filepath.Join(pin, entries[0].Name())
			saved, e := os.ReadFile(path)
			must(e)
			if len(saved) != 64 {
				t.Fatal("unexpected checkpoint size")
			}
			d, sig := a, sigA
			var want error
			switch name {
			case "same_retry":
				must(dqv03DPin(pin, pub, s, a, sigA))
			case "conflicting_pin":
				if !errors.Is(dqv03DPin(pin, pub, s, b, sigB), errDQV02DDenied) {
					t.Fatal("pin conflict accepted")
				}
			case "missing":
				must(os.Remove(path))
				want = err03CPin
			case "truncated":
				must(os.WriteFile(path, saved[:31], 0600))
				want = err03BInvalid
			case "damaged":
				saved[63] ^= 1
				must(os.WriteFile(path, saved, 0600))
				want = err03BInvalid
			case "other_slot":
				s.Epoch++
				want = err03CPin
			case "valid_B":
				d, sig = b, sigB
				want = err03CPin
			case "replacement_control":
				must(os.Rename(pin, pin+".old"))
				must(os.Mkdir(pin, 0700))
				must(dqv03DPin(pin, pub, s, b, sigB))
				d, sig = b, sigB
			}
			restore := func() error {
				digest, found, e := dqv03BRead(pin, pub, s)
				if e != nil {
					return e
				}
				if !found {
					return err03CPin
				}
				return dqv03CRestore(w, r, pub, s, d, sig, &digest)
			}
			e = restore()
			if want != nil {
				if !errors.Is(e, want) {
					t.Fatalf("expected %v got %v", want, e)
				}
				for _, p := range []string{w, r} {
					files, e := os.ReadDir(p)
					must(e)
					if len(files) != 0 {
						t.Fatal("refusal changed recovery stores")
					}
				}
				return
			}
			must(e)
			for _, p := range []string{w, r} {
				got, found, e := dqv03BRead(p, pub, s)
				must(e)
				if !found || got != d {
					t.Fatal("wrong restored value")
				}
			}
			if name == "replacement_control" {
				t.Log("LIMIT_CONFIRMED: replaced checkpoint plus valid B restored B")
			} else {
				now, e := os.ReadFile(path)
				must(e)
				if !bytes.Equal(saved, now) {
					t.Fatal("checkpoint changed")
				}
			}
		})
	}
}

// A separate test authority endorses a signer, slot, value and exact receipt.
// Fixed-width fields with a distinct versioned prefix. No authority secret
// enters the restore function. Caller supplies a trusted verification key.
func dqv03EMessage(pub ed25519.PublicKey, s dqvSlotV072, d [32]byte, sig []byte) []byte {
	h := sha256.Sum256(sig)
	return []byte(fmt.Sprintf("prism/dqv03e/test/v1/%x/%016x/%x/%x/%x", []byte(pub), s.Epoch, s.Scope, d, h))
}

var err03EAuthority = errors.New("invalid authority endorsement")

func dqv03ERestore(pin, w, r string, authority, pub ed25519.PublicKey, s dqvSlotV072, d [32]byte, sig, endorsement []byte) error {
	if len(authority) != ed25519.PublicKeySize || len(pub) != ed25519.PublicKeySize || bytes.Equal(authority, pub) ||
		!ed25519.Verify(authority, dqv03EMessage(pub, s, d, sig), endorsement) {
		return err03EAuthority
	}
	digest, found, e := dqv03BRead(pin, pub, s)
	if e != nil {
		return e
	}
	if !found {
		return err03CPin
	}
	return dqv03CRestore(w, r, pub, s, d, sig, &digest)
}

func TestDQV03EAuthority(t *testing.T) {
	for _, name := range []string{"approved_A", "replaced_B", "untrusted_key", "same_key", "missing", "damaged", "other_epoch", "other_scope", "wrong_signer", "missing_pin", "mismatched_pin", "equivocation_control"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			key, s, a, b := dqv02EFixture()
			pub := key.Public().(ed25519.PublicKey)
			fixture := func(label string) ed25519.PrivateKey {
				seed := sha256.Sum256([]byte("DQV03E lab only " + label))
				return ed25519.NewKeyFromSeed(seed[:])
			}
			issuer := fixture("authority")
			trusted := issuer.Public().(ed25519.PublicKey)
			other := fixture("other")
			root := t.TempDir()
			pin, w, r := filepath.Join(root, "pin"), filepath.Join(root, "w"), filepath.Join(root, "r")
			for _, p := range []string{pin, w, r} {
				must(os.Mkdir(p, 0700))
			}
			sig := ed25519.Sign(key, dqvMessageV072(pub, s, a))
			must(dqv03DPin(pin, pub, s, a, sig))
			d := a
			endorse := func(k ed25519.PrivateKey) []byte { return ed25519.Sign(k, dqv03EMessage(pub, s, d, sig)) }
			proof := endorse(issuer)
			reset := func() { must(os.Rename(pin, pin+".old")); must(os.Mkdir(pin, 0700)) }
			var want error = err03EAuthority
			switch name {
			case "approved_A":
				want = nil
			case "replaced_B", "untrusted_key", "equivocation_control", "mismatched_pin":
				reset()
				sigB := ed25519.Sign(key, dqvMessageV072(pub, s, b))
				must(dqv03DPin(pin, pub, s, b, sigB))
				if name == "mismatched_pin" {
					want = err03CPin
					break
				}
				d, sig = b, sigB
				if name == "untrusted_key" {
					proof = endorse(other)
				}
				if name == "equivocation_control" {
					proof = endorse(issuer)
					want = nil
				}
			case "same_key":
				trusted = pub
				proof = endorse(key)
			case "missing":
				proof = nil
			case "damaged":
				proof[0] ^= 1
			case "other_epoch":
				s.Epoch++
			case "other_scope":
				s.Scope[0] ^= 1
			case "wrong_signer":
				pub = other.Public().(ed25519.PublicKey)
			case "missing_pin":
				reset()
				want = err03CPin
			}
			restore := func() error { return dqv03ERestore(pin, w, r, trusted, pub, s, d, sig, proof) }
			e := restore()
			if want != nil {
				if !errors.Is(e, want) {
					t.Fatalf("expected %v got %v", want, e)
				}
				for _, p := range []string{w, r} {
					files, e := os.ReadDir(p)
					must(e)
					if len(files) != 0 {
						t.Fatal("refusal wrote recovery records")
					}
				}
				return
			}
			must(e)
			must(restore())
			for _, p := range []string{w, r} {
				got, found, e := dqv03BRead(p, pub, s)
				must(e)
				if !found || got != d {
					t.Fatal("incorrect restored record")
				}
			}
			if name == "equivocation_control" {
				t.Log("LIMIT_CONFIRMED: authority endorsed both A and B, replacement restored B")
			}
		})
	}
}

// Fixed, externally trusted ordered committee. Local fixtures only.
type dqv04AMembers [4]ed25519.PublicKey
type dqv04AVote struct {
	index int
	proof []byte
}

var err04AQuorum = errors.New("invalid committee or certificate")

func dqv04APayload(m dqv04AMembers, pub ed25519.PublicKey, s dqvSlotV072, d [32]byte, sig []byte) []byte {
	msg := []byte("prism/dqv04a/test/v1/3of4/")
	for _, k := range m {
		msg = append(msg, k...)
	}
	return append(msg, dqv03EMessage(pub, s, d, sig)...)
}
func dqv04ACheck(m dqv04AMembers, pub ed25519.PublicKey, s dqvSlotV072, d [32]byte, sig []byte, v []dqv04AVote) error {
	if len(v) < 3 || len(v) > 4 || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, dqvMessageV072(pub, s, d), sig) {
		return err04AQuorum
	}
	for i, k := range m {
		if len(k) != ed25519.PublicKeySize || bytes.Equal(k, pub) {
			return err04AQuorum
		}
		for j := 0; j < i; j++ {
			if bytes.Equal(k, m[j]) {
				return err04AQuorum
			}
		}
	}
	msg := dqv04APayload(m, pub, s, d, sig)
	var used [4]bool
	for _, vote := range v {
		i := vote.index
		if i < 0 || i >= 4 || used[i] || !ed25519.Verify(m[i], msg, vote.proof) {
			return err04AQuorum
		}
		used[i] = true
	}
	return nil
}
func TestDQV04ACommittee(t *testing.T) {
	key, s, a, b := dqv02EFixture()
	pub := key.Public().(ed25519.PublicKey)
	var m dqv04AMembers
	var keys [4]ed25519.PrivateKey
	for i := range keys {
		seed := sha256.Sum256([]byte(fmt.Sprintf("public DQV04A fixture %d", i)))
		keys[i] = ed25519.NewKeyFromSeed(seed[:])
		m[i] = keys[i].Public().(ed25519.PublicKey)
	}
	sign := func(d [32]byte) []byte { return ed25519.Sign(key, dqvMessageV072(pub, s, d)) }
	votes := func(d [32]byte, ids ...int) []dqv04AVote {
		msg := dqv04APayload(m, pub, s, d, sign(d))
		var out []dqv04AVote
		for _, i := range ids {
			out = append(out, dqv04AVote{i, ed25519.Sign(keys[i], msg)})
		}
		return out
	}
	t.Run("all_subsets", func(t *testing.T) {
		for mask := 0; mask < 16; mask++ {
			var ids []int
			for i := range m {
				if mask&(1<<i) != 0 {
					ids = append(ids, i)
				}
			}
			e := dqv04ACheck(m, pub, s, a, sign(a), votes(a, ids...))
			if (e == nil) != (len(ids) >= 3) {
				t.Fatalf("mask %d: %v", mask, e)
			}
		}
	})
	for _, name := range []string{"three", "four", "duplicate_vote", "duplicate_member", "unknown_index", "damaged", "other_epoch", "other_committee", "mixed_values", "one_double_vote", "two_double_control"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			root := t.TempDir()
			pin, w, r := filepath.Join(root, "pin"), filepath.Join(root, "w"), filepath.Join(root, "r")
			for _, p := range []string{pin, w, r} {
				must(os.Mkdir(p, 0700))
			}
			restore := func(c dqv04AMembers, slot dqvSlotV072, d [32]byte, v []dqv04AVote) error {
				sig := ed25519.Sign(key, dqvMessageV072(pub, slot, d))
				if e := dqv04ACheck(c, pub, slot, d, sig, v); e != nil {
					return e
				}
				digest, found, e := dqv03BRead(pin, pub, slot)
				if e != nil {
					return e
				}
				if !found {
					return err03CPin
				}
				return dqv03CRestore(w, r, pub, slot, d, sig, &digest)
			}
			must(dqv03DPin(pin, pub, s, a, sign(a)))
			c, slot, d := m, s, a
			v := votes(a, 0, 1, 2)
			ok := false
			switch name {
			case "three":
				ok = true
			case "four":
				v = votes(a, 3, 2, 1, 0)
				ok = true
			case "duplicate_vote":
				v[2] = v[0]
			case "duplicate_member":
				c[3] = c[0]
			case "unknown_index":
				v[1].index = 4
			case "damaged":
				v[2].proof[0] ^= 1
			case "other_epoch":
				slot.Epoch++
			case "other_committee":
				c[3] = ed25519.PublicKey(append([]byte(nil), m[3]...))
				c[3][0] ^= 1
			case "mixed_values":
				v[2] = votes(b, 2)[0]
			case "one_double_vote", "two_double_control":
				must(restore(m, s, a, v))
				for _, p := range []string{pin, w, r} {
					must(os.Rename(p, p+".old"))
					must(os.Mkdir(p, 0700))
				}
				d = b
				must(dqv03DPin(pin, pub, s, b, sign(b)))
				v = votes(b, 0, 3)
				if name == "two_double_control" {
					v = votes(b, 0, 1, 3)
					ok = true
				}
			}
			e := restore(c, slot, d, v)
			if !ok {
				if !errors.Is(e, err04AQuorum) {
					t.Fatalf("expected certificate refusal, got %v", e)
				}
				for _, p := range []string{w, r} {
					files, e := os.ReadDir(p)
					must(e)
					if len(files) != 0 {
						t.Fatal("refusal wrote records")
					}
				}
				return
			}
			must(e)
			for _, p := range []string{w, r} {
				got, found, e := dqv03BRead(p, pub, s)
				must(e)
				if !found || got != d {
					t.Fatal("wrong recovery")
				}
			}
			if name == "two_double_control" {
				t.Log("LIMIT_CONFIRMED: two overlapping double voters allowed B after A with replaced stores")
			}
		})
	}
}

// Dedicated trusted directory per authority. Fixed committee, public lab keys.
func dqv04BFixtures() (dqv04AMembers, [4]ed25519.PrivateKey) {
	var m dqv04AMembers
	var keys [4]ed25519.PrivateKey
	for i := range keys {
		seed := sha256.Sum256([]byte(fmt.Sprintf("public DQV04B fixture %d", i)))
		keys[i] = ed25519.NewKeyFromSeed(seed[:])
		m[i] = keys[i].Public().(ed25519.PublicKey)
	}
	return m, keys
}

func dqv04BVote(dir string, m dqv04AMembers, i int, key ed25519.PrivateKey, pub ed25519.PublicKey, s dqvSlotV072, d [32]byte, sig []byte, after func()) (dqv04AVote, error) {
	var zero dqv04AVote
	if i < 0 || i >= 4 || len(key) != ed25519.PrivateKeySize || !bytes.Equal(m[i], key.Public().(ed25519.PublicKey)) ||
		len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, dqvMessageV072(pub, s, d), sig) {
		return zero, err04AQuorum
	}
	for j, k := range m {
		if len(k) != ed25519.PublicKeySize || bytes.Equal(k, pub) {
			return zero, err04AQuorum
		}
		for n := 0; n < j; n++ {
			if bytes.Equal(k, m[n]) {
				return zero, err04AQuorum
			}
		}
	}
	msg := dqv04APayload(m, pub, s, d, sig)
	if e := dqv02DReserve(dir, pub, s, sha256.Sum256(msg)); e != nil {
		return zero, e
	}
	if after != nil {
		after()
	}
	return dqv04AVote{i, ed25519.Sign(key, msg)}, nil
}

func TestDQV04BChild(t *testing.T) {
	if os.Getenv("DQV04B_CHILD") != "reserve" {
		t.Skip("helper only")
	}
	m, keys := dqv04BFixtures()
	k, s, a, _ := dqv02EFixture()
	pub := k.Public().(ed25519.PublicKey)
	dir, e := filepath.Abs("member0")
	if e != nil {
		t.Fatal(e)
	}
	sig := ed25519.Sign(k, dqvMessageV072(pub, s, a))
	_, e = dqv04BVote(dir, m, 0, keys[0], pub, s, a, sig, func() { os.Exit(75) })
	t.Fatalf("unexpected return: %v", e)
}

func TestDQV04BVote(t *testing.T) {
	for _, name := range []string{"exit_before_vote", "race", "invalid_receipt", "wrong_key", "corrupt", "offline", "new_epoch", "one_reset", "two_resets_control"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			root := t.TempDir()
			m, keys := dqv04BFixtures()
			var dirs [4]string
			for i := range dirs {
				dirs[i] = filepath.Join(root, fmt.Sprintf("member%d", i))
				must(os.Mkdir(dirs[i], 0700))
			}
			k, s, a, b := dqv02EFixture()
			pub := k.Public().(ed25519.PublicKey)
			receipt := func(d [32]byte) []byte { return ed25519.Sign(k, dqvMessageV072(pub, s, d)) }
			vote := func(i int, d [32]byte) (dqv04AVote, error) {
				return dqv04BVote(dirs[i], m, i, keys[i], pub, s, d, receipt(d), nil)
			}
			accept := func(i int, d [32]byte) dqv04AVote {
				t.Helper()
				v, e := vote(i, d)
				must(e)
				if v.index != i || !ed25519.Verify(m[i], dqv04APayload(m, pub, s, d, receipt(d)), v.proof) {
					t.Fatal("invalid vote")
				}
				return v
			}
			reject := func(v dqv04AVote, e, cause error) {
				t.Helper()
				if !errors.Is(e, cause) || len(v.proof) != 0 {
					t.Fatalf("expected refusal %v, got %v proof=%d", cause, e, len(v.proof))
				}
			}
			deny := func(i int, d [32]byte, cause error) { t.Helper(); v, e := vote(i, d); reject(v, e, cause) }
			switch name {
			case "exit_before_vote":
				exe, e := os.Executable()
				must(e)
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDQV04BChild$", "-test.count=1")
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "DQV04B_CHILD=reserve")
				out, e := cmd.CombinedOutput()
				var exit *exec.ExitError
				if !errors.As(e, &exit) || exit.ExitCode() != 75 {
					t.Fatalf("child: %v %s", e, out)
				}
				deny(0, b, errDQV02DDenied)
				x := accept(0, a)
				y := accept(0, a)
				if !bytes.Equal(x.proof, y.proof) {
					t.Fatal("retry changed")
				}
				deny(0, b, errDQV02DDenied)
			case "race":
				type result struct {
					d [32]byte
					v dqv04AVote
					e error
				}
				ch := make(chan result, 2)
				start := make(chan struct{})
				run := func(d [32]byte) { <-start; v, e := vote(0, d); ch <- result{d, v, e} }
				go run(a)
				go run(b)
				close(start)
				x, y := <-ch, <-ch
				if x.e != nil {
					x, y = y, x
				}
				must(x.e)
				reject(y.v, y.e, errDQV02DDenied)
				if !bytes.Equal(accept(0, x.d).proof, x.v.proof) {
					t.Fatal("winner changed")
				}
				deny(0, y.d, errDQV02DDenied)
			case "invalid_receipt", "wrong_key":
				signer, sig := keys[0], receipt(a)
				if name == "wrong_key" {
					signer = keys[1]
				} else {
					sig[0] ^= 1
				}
				v, e := dqv04BVote(dirs[0], m, 0, signer, pub, s, a, sig, nil)
				reject(v, e, err04AQuorum)
				files, e := os.ReadDir(dirs[0])
				must(e)
				if len(files) != 0 {
					t.Fatal("invalid request wrote state")
				}
				accept(0, b)
			case "corrupt":
				accept(0, a)
				files, e := os.ReadDir(dirs[0])
				must(e)
				if len(files) != 1 {
					t.Fatal("expected one record")
				}
				must(os.WriteFile(filepath.Join(dirs[0], files[0].Name()), make([]byte, 64), 0600))
				for _, d := range [][32]byte{a, b} {
					v, e := vote(0, d)
					if e == nil || e.Error() != "corrupt registry entry" || len(v.proof) != 0 {
						t.Fatalf("corruption: %v", e)
					}
				}
			case "offline":
				accept(0, a)
				must(os.Rename(dirs[0], dirs[0]+".down"))
				deny(0, a, os.ErrNotExist)
				deny(0, b, os.ErrNotExist)
				must(os.Rename(dirs[0]+".down", dirs[0]))
				deny(0, b, errDQV02DDenied)
			case "new_epoch":
				accept(0, a)
				s.Epoch++
				accept(0, b)
				s.Epoch--
				deny(0, b, errDQV02DDenied)
			case "one_reset", "two_resets_control":
				first := []dqv04AVote{accept(0, a), accept(1, a), accept(2, a)}
				must(dqv04ACheck(m, pub, s, a, receipt(a), first))
				reset := func(i int) { must(os.Rename(dirs[i], dirs[i]+".old")); must(os.Mkdir(dirs[i], 0700)) }
				reset(0)
				second := []dqv04AVote{accept(0, b), accept(3, b)}
				deny(2, b, errDQV02DDenied)
				if name == "one_reset" {
					deny(1, b, errDQV02DDenied)
					if !errors.Is(dqv04ACheck(m, pub, s, b, receipt(b), second), err04AQuorum) {
						t.Fatal("two votes accepted")
					}
				} else {
					reset(1)
					second = append(second, accept(1, b))
					must(dqv04ACheck(m, pub, s, b, receipt(b), second))
					t.Log("LIMIT_CONFIRMED: two reset voter stores permitted conflicting certificates")
				}
			}
		})
	}
}

// Each worker runs in a private request directory. Only its voter's
// persistent directory is reused across requests. Test fixtures only.
func TestDQV04CWorker(t *testing.T) {
	if os.Getenv("DQV04C_WORKER") != "lab" {
		t.Skip("helper only")
	}
	req, e := os.ReadFile("request")
	if e != nil || len(req) != 2 || req[0] > 3 || req[1] > 1 {
		t.Fatalf("invalid request %v", e)
	}
	i := int(req[0])
	m, keys := dqv04BFixtures()
	k, s, a, b := dqv02EFixture()
	d := a
	if req[1] == 1 {
		d = b
	}
	pub := k.Public().(ed25519.PublicKey)
	dir, e := filepath.Abs(filepath.Join("..", fmt.Sprintf("member%d", i)))
	if e != nil {
		t.Fatal(e)
	}
	sig := ed25519.Sign(k, dqvMessageV072(pub, s, d))
	v, e := dqv04BVote(dir, m, i, keys[i], pub, s, d, sig, nil)
	if errors.Is(e, errDQV02DDenied) && len(v.proof) == 0 {
		os.Exit(77)
	}
	if e != nil || v.index != i || len(v.proof) != ed25519.SignatureSize {
		t.Fatalf("vote failed: %v", e)
	}
	if e := os.WriteFile("proof", v.proof, 0600); e != nil {
		t.Fatal(e)
	}
	os.Exit(76)
}

func TestDQV04CProcesses(t *testing.T) {
	for _, name := range []string{"four", "one_absent", "two_absent", "split", "restart", "same_voter_race"} {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			root := t.TempDir()
			m, _ := dqv04BFixtures()
			for i := range m {
				must(os.Mkdir(filepath.Join(root, fmt.Sprintf("member%d", i)), 0700))
			}
			k, s, a, b := dqv02EFixture()
			pub := k.Public().(ed25519.PublicKey)
			ds := [2][32]byte{a, b}
			receipt := func(d [32]byte) []byte { return ed25519.Sign(k, dqvMessageV072(pub, s, d)) }
			exe, e := os.Executable()
			must(e)
			type result struct {
				i, j int
				dir  string
				e    error
				out  []byte
			}
			// Codes 0..3 request A, codes 4..7 request B from member code%4.
			batch := func(codes ...int) ([2][]dqv04AVote, int) {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				ch := make(chan result, len(codes))
				gate := make(chan struct{})
				for _, code := range codes {
					i, j := code%4, code/4
					dir, e := os.MkdirTemp(root, "request-")
					must(e)
					must(os.WriteFile(filepath.Join(dir, "request"), []byte{byte(i), byte(j)}, 0600))
					cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDQV04CWorker$", "-test.count=1")
					cmd.Dir = dir
					cmd.Env = append(os.Environ(), "DQV04C_WORKER=lab")
					go func(c *exec.Cmd, res result) { <-gate; res.out, res.e = c.CombinedOutput(); ch <- res }(cmd, result{i: i, j: j, dir: dir})
				}
				close(gate)
				var results []result
				for range codes {
					results = append(results, <-ch)
				}
				var votes [2][]dqv04AVote
				refusals := 0
				for _, res := range results {
					var exit *exec.ExitError
					if !errors.As(res.e, &exit) {
						t.Fatalf("worker exit: %v %s", res.e, res.out)
					}
					proof, e := os.ReadFile(filepath.Join(res.dir, "proof"))
					switch exit.ExitCode() {
					case 77:
						if !errors.Is(e, os.ErrNotExist) {
							t.Fatal("refusal left proof")
						}
						refusals++
					case 76:
						must(e)
						d := ds[res.j]
						if !ed25519.Verify(m[res.i], dqv04APayload(m, pub, s, d, receipt(d)), proof) {
							t.Fatal("wrong proof")
						}
						votes[res.j] = append(votes[res.j], dqv04AVote{res.i, proof})
					default:
						t.Fatalf("worker %d failed: %v %s", res.i, res.e, res.out)
					}
				}
				for j, d := range ds {
					e := dqv04ACheck(m, pub, s, d, receipt(d), votes[j])
					if len(votes[j]) >= 3 {
						must(e)
					} else if !errors.Is(e, err04AQuorum) {
						t.Fatal("minority accepted")
					}
				}
				return votes, refusals
			}
			expect := func(na, nb, nr int, codes ...int) {
				t.Helper()
				v, r := batch(codes...)
				if len(v[0]) != na || len(v[1]) != nb || r != nr {
					t.Fatalf("got A=%d B=%d refused=%d", len(v[0]), len(v[1]), r)
				}
			}
			switch name {
			case "four":
				expect(4, 0, 0, 0, 1, 2, 3)
			case "one_absent":
				expect(3, 0, 0, 0, 1, 2)
			case "two_absent":
				expect(2, 0, 0, 0, 1)
			case "split":
				expect(2, 2, 0, 0, 1, 6, 7)
				expect(0, 0, 4, 4, 5, 2, 3)
				expect(2, 2, 0, 0, 1, 6, 7)
				t.Log("HALT_CONFIRMED: 2-2 split persists across worker restarts")
			case "restart":
				expect(3, 0, 0, 0, 1, 2)
				expect(0, 1, 3, 4, 5, 6, 7)
				expect(3, 0, 1, 0, 1, 2, 3)
			case "same_voter_race":
				v, r := batch(0, 4)
				if r != 1 || len(v[0])+len(v[1]) != 1 {
					t.Fatal("expected exactly one winner")
				}
				again, n := batch(4, 0)
				if n != 1 || len(again[0]) != len(v[0]) || len(again[1]) != len(v[1]) {
					t.Fatal("winner changed")
				}
			}
		})
	}
}

// Read-only inspection of signed evidence for two distinct candidate values.
// The committee and slot come from trusted configuration, not the reporter.
type dqv04DObservation struct {
	side int
	vote dqv04AVote
}

func dqv04DInspect(m dqv04AMembers, pub ed25519.PublicKey, s dqvSlotV072, ds [2][32]byte, sigs [2][]byte, reports []dqv04DObservation) (string, error) {
	if ds[0] == ds[1] || len(pub) != ed25519.PublicKeySize || len(reports) > 16 {
		return "", err04AQuorum
	}
	for i, k := range m {
		if len(k) != ed25519.PublicKeySize || bytes.Equal(k, pub) {
			return "", err04AQuorum
		}
		for j := 0; j < i; j++ {
			if bytes.Equal(k, m[j]) {
				return "", err04AQuorum
			}
		}
	}
	var msgs [2][]byte
	for j, d := range ds {
		if !ed25519.Verify(pub, dqvMessageV072(pub, s, d), sigs[j]) {
			return "", err04AQuorum
		}
		msgs[j] = dqv04APayload(m, pub, s, d, sigs[j])
	}
	var seen [4]int
	var groups [2][]dqv04AVote
	double := false
	for _, r := range reports {
		i, j := r.vote.index, r.side
		if i < 0 || i >= 4 || j < 0 || j > 1 || !ed25519.Verify(m[i], msgs[j], r.vote.proof) {
			return "", err04AQuorum
		}
		bit := 1 << j
		if seen[i]&bit != 0 {
			continue
		}
		seen[i] |= bit
		if seen[i] == 3 {
			double = true
		}
		groups[j] = append(groups[j], r.vote)
	}
	var cert [2]bool
	for j, g := range groups {
		if len(g) >= 3 {
			if e := dqv04ACheck(m, pub, s, ds[j], sigs[j], g); e != nil {
				return "", e
			}
			cert[j] = true
		}
	}
	switch {
	case cert[0] && cert[1]:
		return "conflicting_certificates", nil
	case double:
		return "double_vote", nil
	case cert[0]:
		return "certificate_A", nil
	case cert[1]:
		return "certificate_B", nil
	case len(groups[0]) == 2 && len(groups[1]) == 2:
		return "observed_split", nil
	default:
		return "incomplete", nil
	}
}

func TestDQV04DEvidence(t *testing.T) {
	m, keys := dqv04BFixtures()
	k, s, a, b := dqv02EFixture()
	pub := k.Public().(ed25519.PublicKey)
	ds := [2][32]byte{a, b}
	var sigs [2][]byte
	var all [8]dqv04DObservation
	for j, d := range ds {
		sigs[j] = ed25519.Sign(k, dqvMessageV072(pub, s, d))
		for i, key := range keys {
			proof := ed25519.Sign(key, dqv04APayload(m, pub, s, d, sigs[j]))
			all[4*j+i] = dqv04DObservation{j, dqv04AVote{i, proof}}
		}
	}
	inspect := func(t *testing.T, want string, ids ...int) {
		t.Helper()
		var reports []dqv04DObservation
		for _, id := range ids {
			reports = append(reports, all[id])
		}
		got, e := dqv04DInspect(m, pub, s, ds, sigs, reports)
		if e != nil || got != want {
			t.Fatalf("%v: expected %s got %s %v", ids, want, got, e)
		}
	}
	t.Run("all_81_views", func(t *testing.T) {
		for n := 0; n < 81; n++ {
			var ids []int
			na, nb, x := 0, 0, n
			for i := 0; i < 4; i++ {
				switch x % 3 {
				case 1:
					na++
					ids = append(ids, i)
				case 2:
					nb++
					ids = append(ids, 4+i)
				}
				x /= 3
			}
			want := "incomplete"
			if na >= 3 {
				want = "certificate_A"
			} else if nb >= 3 {
				want = "certificate_B"
			} else if na == 2 && nb == 2 {
				want = "observed_split"
			}
			inspect(t, want, ids...)
		}
	})
	t.Run("hidden_third", func(t *testing.T) {
		inspect(t, "incomplete", 0, 1, 7)
		inspect(t, "certificate_A", 0, 1, 7, 2)
		inspect(t, "observed_split", 0, 1, 7, 6)
	})
	t.Run("duplicates", func(t *testing.T) {
		inspect(t, "incomplete", 0, 1, 0, 1, 7, 7)
		inspect(t, "observed_split", 7, 1, 6, 0, 1, 7)
	})
	t.Run("late_double_vote", func(t *testing.T) {
		inspect(t, "observed_split", 0, 1, 6, 7)
		inspect(t, "double_vote", 0, 1, 6, 7, 2)
		inspect(t, "double_vote", 2, 6, 0, 1, 7)
		t.Log("LIMIT_CONFIRMED: observed split does not exclude a hidden vote")
	})
	t.Run("two_certificates", func(t *testing.T) { inspect(t, "conflicting_certificates", 0, 1, 2, 4, 5, 7) })
	for _, name := range []string{"damaged_duplicate", "wrong_epoch", "wrong_member", "bad_receipt", "invalid_side", "wrong_committee", "same_value"} {
		t.Run(name, func(t *testing.T) {
			c, slot, values, receipts := m, s, ds, sigs
			reports := []dqv04DObservation{all[0], all[1], all[2], all[0]}
			switch name {
			case "damaged_duplicate":
				proof := append([]byte(nil), reports[3].vote.proof...)
				proof[0] ^= 1
				reports[3].vote.proof = proof
			case "wrong_epoch":
				slot.Epoch++
			case "wrong_member":
				reports[3].vote.index = 3
			case "bad_receipt":
				receipts[1] = receipts[0]
			case "invalid_side":
				reports[3].side = 2
			case "wrong_committee":
				c[0], c[1] = c[1], c[0]
			case "same_value":
				values[1] = values[0]
				receipts[1] = receipts[0]
			}
			got, e := dqv04DInspect(c, pub, slot, values, receipts, reports)
			if !errors.Is(e, err04AQuorum) || got != "" {
				t.Fatalf("expected rejection got %s %v", got, e)
			}
		})
	}
}

// Preserve both certificates and the identities of double voters.
// Masks refer to trusted committee positions. No recovery or release action.
type dqv04ESummary struct {
	votes        [2]uint8
	certificates [2]bool
	double       uint8
	missing      uint8
	split        bool
}

func dqv04ESummarize(m dqv04AMembers, pub ed25519.PublicKey, s dqvSlotV072, ds [2][32]byte, sigs [2][]byte, reports []dqv04DObservation) (dqv04ESummary, error) {
	var zero, out dqv04ESummary
	if _, e := dqv04DInspect(m, pub, s, ds, sigs, reports); e != nil {
		return zero, e
	}
	var groups [2][]dqv04AVote
	for _, r := range reports {
		bit := uint8(1) << r.vote.index
		if out.votes[r.side]&bit != 0 {
			continue
		}
		out.votes[r.side] |= bit
		groups[r.side] = append(groups[r.side], r.vote)
	}
	for j, g := range groups {
		if len(g) >= 3 {
			if e := dqv04ACheck(m, pub, s, ds[j], sigs[j], g); e != nil {
				return zero, e
			}
			out.certificates[j] = true
		}
	}
	out.double = out.votes[0] & out.votes[1]
	out.missing = 15 &^ (out.votes[0] | out.votes[1])
	out.split = out.double == 0 && len(groups[0]) == 2 && len(groups[1]) == 2
	return out, nil
}
func TestDQV04ESummary(t *testing.T) {
	m, keys := dqv04BFixtures()
	k, s, a, b := dqv02EFixture()
	pub := k.Public().(ed25519.PublicKey)
	ds := [2][32]byte{a, b}
	var sigs [2][]byte
	var all [8]dqv04DObservation
	for j, d := range ds {
		sigs[j] = ed25519.Sign(k, dqvMessageV072(pub, s, d))
		for i, key := range keys {
			all[j*4+i] = dqv04DObservation{j, dqv04AVote{i, ed25519.Sign(key, dqv04APayload(m, pub, s, d, sigs[j]))}}
		}
	}
	read := func(t *testing.T, rs []dqv04DObservation) dqv04ESummary {
		t.Helper()
		out, e := dqv04ESummarize(m, pub, s, ds, sigs, rs)
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	t.Run("all_256_views", func(t *testing.T) {
		var none, one, both, split, overlap int
		for x := 0; x < 256; x++ {
			var rs []dqv04DObservation
			var want dqv04ESummary
			var counts [2]int
			for i := 0; i < 4; i++ {
				state := (x >> (2 * i)) & 3
				if state == 0 {
					want.missing |= 1 << i
				}
				if state == 3 {
					want.double |= 1 << i
				}
				for j := 0; j < 2; j++ {
					if state&(1<<j) != 0 {
						rs = append(rs, all[j*4+i])
						counts[j]++
						want.votes[j] |= 1 << i
					}
				}
			}
			want.certificates = [2]bool{counts[0] >= 3, counts[1] >= 3}
			want.split = counts == [2]int{2, 2} && want.missing == 0
			got := read(t, rs)
			if got != want {
				t.Fatalf("view %d got %+v want %+v", x, got, want)
			}
			if got.split {
				split++
			}
			switch got.certificates {
			case [2]bool{true, true}:
				both++
				if got.double == 0 || got.double&(got.double-1) == 0 {
					t.Fatal("insufficient intersection")
				}
			case [2]bool{}:
				none++
			default:
				one++
				if got.double != 0 {
					overlap++
				}
			}
		}
		t.Logf("VIEWS_256 none=%d one=%d both=%d split=%d one_with_double=%d", none, one, both, split, overlap)
		if none != 121 || one != 110 || both != 25 || split != 6 || overlap != 92 {
			t.Fatal("unexpected distribution")
		}
	})
	t.Run("late_vote", func(t *testing.T) {
		rs := []dqv04DObservation{all[0], all[1], all[6], all[7]}
		if !read(t, rs).split {
			t.Fatal("expected split")
		}
		rs = append(rs, all[2])
		x := read(t, rs)
		if x.split || x.double != 4 || x.certificates != [2]bool{true, false} {
			t.Fatalf("lost evidence %+v", x)
		}
		y := read(t, append(rs, all[4]))
		if y.double != 5 || y.certificates != [2]bool{true, true} {
			t.Fatalf("lost conflict %+v", y)
		}
	})
	t.Run("order_duplicates", func(t *testing.T) {
		rs := []dqv04DObservation{all[7], all[6], all[1], all[2], all[0]}
		x := read(t, rs)
		if x != read(t, []dqv04DObservation{all[0], all[0], all[2], all[1], all[6], all[7], all[6]}) {
			t.Fatal("order affected summary")
		}
	})
	t.Run("limit_16", func(t *testing.T) {
		rs := append(append([]dqv04DObservation{}, all[:]...), all[:]...)
		if read(t, rs).double != 15 {
			t.Fatal("lost votes")
		}
		out, e := dqv04ESummarize(m, pub, s, ds, sigs, append(rs, all[0]))
		if !errors.Is(e, err04AQuorum) || out != (dqv04ESummary{}) {
			t.Fatal("oversized input returned evidence")
		}
	})
	t.Run("damaged_tail", func(t *testing.T) {
		bad := all[0]
		bad.vote.proof = nil
		out, e := dqv04ESummarize(m, pub, s, ds, sigs, append(all[:3:3], bad))
		if !errors.Is(e, err04AQuorum) || out != (dqv04ESummary{}) {
			t.Fatal("invalid batch returned partial summary")
		}
	})
}
