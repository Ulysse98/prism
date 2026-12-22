//go:build linux

package usefulwork

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func dqvFixtureV072(t *testing.T) (
	string,
	ed25519.PublicKey,
	ed25519.PrivateKey,
	dqvSlotV072,
	[32]byte,
	[32]byte,
) {
	t.Helper()

	seed := sha256.Sum256([]byte("DQV02A verifier"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)

	root := filepath.Join(t.TempDir(), "signer")
	if err := dqvInitV072(root, pub); err != nil {
		t.Fatal(err)
	}

	slot := dqvSlotV072{
		Epoch: 1,
		Scope: sha256.Sum256([]byte("chain/job/instance")),
	}

	a := sha256.Sum256([]byte("evidence A"))
	b := sha256.Sum256([]byte("evidence B"))

	return root, pub, priv, slot, a, b
}

func TestDQV02ADurableSigner(t *testing.T) {

	t.Run("FirstAuthorization", func(t *testing.T) {
		root, pub, priv, slot, a, _ := dqvFixtureV072(t)

		sig, err := dqvSignV072(root, priv, slot, a)
		if err != nil {
			t.Fatal(err)
		}

		msg := dqvMessageV072(pub, slot, a)
		if !ed25519.Verify(pub, msg, sig) {
			t.Fatal("invalid signature")
		}

		data, err := os.ReadFile(
			filepath.Join(root, dqvRecordNameV072(msg)),
		)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, dqvRecordV072(msg)) {
			t.Fatal("persistent authorization mismatch")
		}
	})

	t.Run("IdempotentReplay", func(t *testing.T) {
		root, _, priv, slot, a, _ := dqvFixtureV072(t)

		first, err := dqvSignV072(root, priv, slot, a)
		if err != nil {
			t.Fatal(err)
		}

		second, err := dqvSignV072(root, priv, slot, a)
		if err != nil || !bytes.Equal(first, second) {
			t.Fatal("non-idempotent replay", err)
		}
	})

	t.Run("ConflictingEvidence", func(t *testing.T) {
		root, _, priv, slot, a, b := dqvFixtureV072(t)

		if _, err := dqvSignV072(root, priv, slot, a); err != nil {
			t.Fatal(err)
		}

		sig, err := dqvSignV072(root, priv, slot, b)
		if !errors.Is(err, dqvErrConflictV072) || sig != nil {
			t.Fatal("conflict not rejected", err)
		}
	})

	t.Run("IndependentEpochAndScope", func(t *testing.T) {
		root, pub, priv, slot, a, b := dqvFixtureV072(t)

		sig, err := dqvSignV072(root, priv, slot, a)
		if err != nil {
			t.Fatal(err)
		}

		other := slot
		other.Epoch++

		if ed25519.Verify(
			pub, dqvMessageV072(pub, other, a), sig,
		) {
			t.Fatal("cross-epoch signature replay")
		}

		if _, err := dqvSignV072(root, priv, other, b); err != nil {
			t.Fatal(err)
		}

		other = slot
		other.Scope = sha256.Sum256([]byte("another instance"))

		if ed25519.Verify(
			pub, dqvMessageV072(pub, other, a), sig,
		) {
			t.Fatal("cross-scope signature replay")
		}

		if _, err := dqvSignV072(root, priv, other, b); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("CorruptRecord", func(t *testing.T) {
		root, pub, priv, slot, a, _ := dqvFixtureV072(t)

		if _, err := dqvSignV072(root, priv, slot, a); err != nil {
			t.Fatal(err)
		}

		msg := dqvMessageV072(pub, slot, a)
		path := filepath.Join(root, dqvRecordNameV072(msg))

		record := dqvRecordV072(msg)
		record[len(record)-1] ^= 1

		if err := os.WriteFile(path, record, 0600); err != nil {
			t.Fatal(err)
		}

		sig, err := dqvSignV072(root, priv, slot, a)
		if err == nil || sig != nil {
			t.Fatal("corrupt record accepted")
		}
	})

	t.Run("SymlinkRecord", func(t *testing.T) {
		root, pub, priv, slot, a, _ := dqvFixtureV072(t)

		msg := dqvMessageV072(pub, slot, a)
		path := filepath.Join(root, dqvRecordNameV072(msg))

		if err := os.Symlink(
			filepath.Join(root, "missing"), path,
		); err != nil {
			t.Fatal(err)
		}

		sig, err := dqvSignV072(root, priv, slot, a)
		if err == nil || sig != nil {
			t.Fatal("symlink accepted")
		}
	})

	t.Run("MissingIdentity", func(t *testing.T) {
		root, _, priv, slot, a, _ := dqvFixtureV072(t)

		if err := os.Remove(
			filepath.Join(root, "identity.v1"),
		); err != nil {
			t.Fatal(err)
		}

		sig, err := dqvSignV072(root, priv, slot, a)
		if err == nil || sig != nil {
			t.Fatal("missing identity accepted")
		}
	})

	t.Run("NoImplicitInitialization", func(t *testing.T) {
		root, _, priv, slot, a, _ := dqvFixtureV072(t)
		missing := root + "-missing"

		sig, err := dqvSignV072(missing, priv, slot, a)
		if err == nil || sig != nil {
			t.Fatal("missing store accepted")
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Fatal("store unexpectedly created")
		}
	})

	t.Run("WrongSigner", func(t *testing.T) {
		root, _, _, slot, a, _ := dqvFixtureV072(t)

		seed := sha256.Sum256([]byte("other verifier"))
		priv := ed25519.NewKeyFromSeed(seed[:])

		sig, err := dqvSignV072(root, priv, slot, a)
		if err == nil || sig != nil {
			t.Fatal("wrong signer accepted")
		}
	})

	t.Run("InvalidContext", func(t *testing.T) {
		root, _, priv, slot, a, _ := dqvFixtureV072(t)

		slot.Epoch = 0

		sig, err := dqvSignV072(root, priv, slot, a)
		if err == nil || sig != nil {
			t.Fatal("zero epoch accepted")
		}
	})

	t.Run("ConcurrentConflicts", func(t *testing.T) {
		root, pub, priv, slot, a, b := dqvFixtureV072(t)

		type result struct {
			digest [32]byte
			sig    []byte
			err    error
		}

		const workers = 32

		start := make(chan struct{})
		out := make(chan result, workers)

		var wg sync.WaitGroup

		for i := 0; i < workers; i++ {
			digest := a
			if i%2 == 1 {
				digest = b
			}

			wg.Add(1)
			go func(d [32]byte) {
				defer wg.Done()
				<-start

				sig, err := dqvSignV072(root, priv, slot, d)
				out <- result{d, sig, err}
			}(digest)
		}

		close(start)
		wg.Wait()
		close(out)

		accepted := map[[32]byte]int{}
		rejected := 0

		for r := range out {
			if r.err != nil {
				if !errors.Is(r.err, dqvErrConflictV072) ||
					r.sig != nil {
					t.Fatal("unexpected error", r.err)
				}
				rejected++
				continue
			}

			if !ed25519.Verify(
				pub,
				dqvMessageV072(pub, slot, r.digest),
				r.sig,
			) {
				t.Fatal("invalid concurrent signature")
			}

			accepted[r.digest]++
		}

		if len(accepted) != 1 || rejected != workers/2 {
			t.Fatalf(
				"equivocation: accepted=%v rejected=%d",
				accepted, rejected,
			)
		}

		for _, count := range accepted {
			if count != workers/2 {
				t.Fatal("unexpected acceptance count", count)
			}
		}

		t.Logf(
			"CONCURRENCY PASS: workers=%d accepted=%d rejected=%d",
			workers, workers-rejected, rejected,
		)
	})

	t.Log("DQV02A DURABLE SIGNER PASS")
}
