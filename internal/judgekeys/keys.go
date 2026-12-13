// Package judgekeys stores judge credentials outside the application configuration.
package judgekeys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var errUnavailable = errors.New("keychain unavailable")

type keychain interface {
	put(service, account, key string) error
	get(service, account string) (string, error)
	delete(service, account string) error
}

type store struct{ keychain keychain }

// Put stores a key under a fresh reference. Existing keys are never replaced.
func Put(root, key string) (string, error) { return (store{platformKeychain()}).put(root, key) }

// Get retrieves the key associated with a reference in this state root.
func Get(root, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return (store{platformKeychain()}).getContext(ctx, root, ref)
}

// GetContext retrieves a key with cancellation applied to keychain operations.
func GetContext(ctx context.Context, root, ref string) (string, error) {
	return (store{platformKeychain()}).getContext(ctx, root, ref)
}

// Delete removes the key associated with a reference in this state root.
func Delete(root, ref string) error { return (store{platformKeychain()}).delete(root, ref) }

func identity(root string) (string, error) {
	if root == "" {
		return "", errors.New("empty state root")
	}
	path, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", errors.New("invalid state root")
	}
	defer unix.Close(fd)
	if err := checkDir(fd, false); err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", errors.New("invalid state root")
	}
	hash := sha256.Sum256([]byte(path))
	return hex.EncodeToString(hash[:]), nil
}
func checkDir(fd int, strict bool) error {
	var s unix.Stat_t
	if err := unix.Fstat(fd, &s); err != nil {
		return err
	}
	if s.Mode&unix.S_IFMT != unix.S_IFDIR || s.Uid != uint32(unix.Geteuid()) || s.Mode&0022 != 0 || (strict && s.Mode&07777 != 0700) {
		return errors.New("insecure key directory")
	}
	return nil
}
func newRef(prefix, id string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + id + hex.EncodeToString(b), nil
}
func validRef(ref string) bool {
	if len(ref) != 129 || (ref[0] != 'k' && ref[0] != 'f') {
		return false
	}
	_, err := hex.DecodeString(ref[1:])
	return err == nil && ref[1:] == strings.ToLower(ref[1:])
}
func (s store) put(root, key string) (string, error) {
	id, err := identity(root)
	if err != nil {
		return "", err
	}
	if len(key) > 1<<20 {
		return "", errors.New("key too large")
	}
	if key == "" {
		return "", errors.New("empty key")
	}
	ref, err := newRef("k", id)
	if err != nil {
		return "", err
	}
	err = s.keychain.put(id, ref, key)
	if err == nil {
		return ref, nil
	}
	if !errors.Is(err, errUnavailable) {
		return "", err
	}
	ref, err = newRef("f", id)
	if err != nil {
		return "", err
	}
	if err = putFile(root, ref, key); err != nil {
		return "", err
	}
	return ref, nil
}
func (s store) get(root, ref string) (string, error) {
	return s.getContext(context.Background(), root, ref)
}
func (s store) getContext(ctx context.Context, root, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !validRef(ref) {
		return "", errors.New("invalid key reference")
	}
	id, err := identity(root)
	if err != nil {
		return "", err
	}
	if ref[1:65] != id {
		return "", errors.New("key reference belongs to another state root")
	}
	if ref[0] == 'k' {
		if k, ok := s.keychain.(interface {
			getContext(context.Context, string, string) (string, error)
		}); ok {
			return k.getContext(ctx, id, ref)
		}
		return s.keychain.get(id, ref)
	}
	return getFile(root, ref)
}
func (s store) delete(root, ref string) error {
	if !validRef(ref) {
		return errors.New("invalid key reference")
	}
	id, err := identity(root)
	if err != nil {
		return err
	}
	if ref[1:65] != id {
		return errors.New("key reference belongs to another state root")
	}
	if ref[0] == 'k' {
		return s.keychain.delete(id, ref)
	}
	return deleteFile(root, ref)
}
func fileDir(root string, create bool) (int, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer unix.Close(fd)
	if err = checkDir(fd, false); err != nil {
		return -1, err
	}
	if create {
		if err = unix.Mkdirat(fd, "judge-keys", 0700); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, err
		}
	}
	d, err := unix.Openat(fd, "judge-keys", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	if err = checkDir(d, true); err != nil {
		unix.Close(d)
		return -1, err
	}
	return d, nil
}
func checkFile(fd int) error {
	var s unix.Stat_t
	if err := unix.Fstat(fd, &s); err != nil {
		return err
	}
	if s.Mode&unix.S_IFMT != unix.S_IFREG || s.Mode&07777 != 0600 || s.Uid != uint32(unix.Geteuid()) || s.Nlink != 1 {
		return errors.New("insecure key file")
	}
	return nil
}
func wrapErr(op string, err error) error { return fmt.Errorf("%s key: %w", op, err) }
