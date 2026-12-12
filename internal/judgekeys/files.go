package judgekeys

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func putFile(root, ref, key string) error {
	d, err := fileDir(root, true)
	if err != nil {
		return wrapErr("open", err)
	}
	defer unix.Close(d)
	fd, err := unix.Openat(d, ref, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return wrapErr("create", err)
	}
	f := os.NewFile(uintptr(fd), "key")
	if err = checkFile(fd); err == nil {
		_, err = io.WriteString(f, key)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = unix.Unlinkat(d, ref, 0)
		return wrapErr("write", err)
	}
	return nil
}
func getFile(root, ref string) (string, error) {
	d, err := fileDir(root, false)
	if err != nil {
		return "", wrapErr("open", err)
	}
	defer unix.Close(d)
	fd, err := unix.Openat(d, ref, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", wrapErr("open", err)
	}
	f := os.NewFile(uintptr(fd), "key")
	defer f.Close()
	if err = checkFile(fd); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		return "", err
	}
	if len(b) > 1<<20 {
		return "", os.ErrInvalid
	}
	return string(b), nil
}
func deleteFile(root, ref string) error {
	d, err := fileDir(root, false)
	if err != nil {
		return wrapErr("open", err)
	}
	defer unix.Close(d)
	fd, err := unix.Openat(d, ref, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return wrapErr("open", err)
	}
	defer unix.Close(fd)
	if err = checkFile(fd); err != nil {
		return err
	}
	return unix.Unlinkat(d, ref, 0)
}
