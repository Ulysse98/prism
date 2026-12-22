//go:build linux

package usefulwork

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

var dqvErrConflictV072 = errors.New(
	"DQV: conflicting evidence already authorized",
)

type dqvSlotV072 struct {
	Epoch uint64
	Scope [32]byte
}

func dqvOpenDirV072(path string) (*os.File, error) {
	f, err := os.OpenFile(path,
		os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW,
		0)
	if err != nil {
		return nil, err
	}

	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}

	if !st.IsDir() || st.Mode().Perm() != 0700 {
		f.Close()
		return nil, errors.New("DQV: unsafe store directory")
	}

	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Getuid()) {
		f.Close()
		return nil, errors.New("DQV: invalid store owner")
	}

	return f, nil
}

func dqvReadV072(path string, size int) ([]byte, error) {
	f, err := os.OpenFile(path,
		os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK,
		0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}

	if !st.Mode().IsRegular() ||
		st.Mode().Perm() != 0600 ||
		st.Size() != int64(size) {
		return nil, errors.New("DQV: invalid store record")
	}

	data, err := io.ReadAll(
		io.LimitReader(f, int64(size)+1),
	)
	if err != nil {
		return nil, err
	}
	if len(data) != size {
		return nil, errors.New("DQV: invalid record length")
	}

	return data, nil
}

// Publish a fully synced record without replacing an
// existing authorization.
func dqvPublishV072(
	root, name string,
	data []byte,
) error {
	f, err := os.CreateTemp(root, ".pending-")
	if err != nil {
		return err
	}

	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()

	n, err := f.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}

	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	// Atomic publication; never overwrite a record.
	if err := os.Link(tmp, filepath.Join(root, name)); err != nil {
		return err
	}

	return nil
}

// Explicit initialization only. Never recreate an
// existing or missing store during signing.
func dqvInitV072(
	root string,
	pub ed25519.PublicKey,
) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("DQV: invalid public key")
	}

	root = filepath.Clean(root)

	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}

	dir, err := dqvOpenDirV072(root)
	if err != nil {
		return err
	}
	defer dir.Close()

	if err := dqvPublishV072(root, "identity.v1", pub); err != nil {
		return err
	}

	if err := dir.Sync(); err != nil {
		return err
	}

	parent, err := os.Open(filepath.Dir(root))
	if err != nil {
		return err
	}
	defer parent.Close()

	return parent.Sync()
}

// Experimental DQV signature domain. Not a QPB or
// production settlement authorization.
func dqvMessageV072(
	pub ed25519.PublicKey,
	slot dqvSlotV072,
	digest [32]byte,
) []byte {
	msg := []byte("PRISM/DQV/SIGN/V072\x00")
	msg = append(msg, pub...)
	msg = binary.BigEndian.AppendUint64(msg, slot.Epoch)
	msg = append(msg, slot.Scope[:]...)
	msg = append(msg, digest[:]...)
	return msg
}

func dqvRecordV072(msg []byte) []byte {
	sum := sha256.Sum256(msg)
	record := append([]byte(nil), msg...)
	return append(record, sum[:]...)
}

func dqvRecordNameV072(msg []byte) string {
	// Exclude the evidence digest: conflicting evidence
	// must resolve to exactly the same persistent slot.
	id := sha256.Sum256(msg[:len(msg)-32])
	return hex.EncodeToString(id[:]) + ".authorization"
}

func dqvSignV072(
	root string,
	priv ed25519.PrivateKey,
	slot dqvSlotV072,
	digest [32]byte,
) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("DQV: invalid private key")
	}

	canonical := ed25519.NewKeyFromSeed(priv.Seed())
	if !bytes.Equal(canonical, priv) {
		return nil, errors.New("DQV: inconsistent private key")
	}

	if slot.Epoch == 0 ||
		slot.Scope == ([32]byte{}) ||
		digest == ([32]byte{}) {
		return nil, errors.New("DQV: invalid signing context")
	}

	pub := canonical.Public().(ed25519.PublicKey)
	root = filepath.Clean(root)

	dir, err := dqvOpenDirV072(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	if err := syscall.Flock(
		int(dir.Fd()), syscall.LOCK_EX,
	); err != nil {
		return nil, err
	}
	defer syscall.Flock(int(dir.Fd()), syscall.LOCK_UN)

	identity, err := dqvReadV072(
		filepath.Join(root, "identity.v1"),
		ed25519.PublicKeySize,
	)
	if err != nil {
		return nil, fmt.Errorf("DQV: identity: %w", err)
	}

	if !bytes.Equal(identity, pub) {
		return nil, errors.New("DQV: signer identity mismatch")
	}

	msg := dqvMessageV072(pub, slot, digest)
	record := dqvRecordV072(msg)
	name := dqvRecordNameV072(msg)

	existing, err := dqvReadV072(
		filepath.Join(root, name),
		len(record),
	)

	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := dqvPublishV072(root, name, record); err != nil {
			return nil, err
		}

	case err != nil:
		return nil, err

	default:
		body := existing[:len(existing)-32]
		checksum := existing[len(existing)-32:]
		expected := sha256.Sum256(body)

		if !bytes.Equal(checksum, expected[:]) {
			return nil, errors.New("DQV: corrupt authorization")
		}

		if !bytes.Equal(existing, record) {
			return nil, dqvErrConflictV072
		}
	}

	// Required even for replay after an interrupted
	// publication. Never emit a signature before fsync.
	if err := dir.Sync(); err != nil {
		return nil, err
	}

	return ed25519.Sign(canonical, msg), nil
}
