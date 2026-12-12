//go:build darwin

package judgekeys

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"strings"
)

type macKeychain struct{}

func platformKeychain() keychain { return macKeychain{} }
func (macKeychain) put(service, account, key string) error {
	if _, err := os.Stat("/usr/bin/security"); errors.Is(err, os.ErrNotExist) {
		return errUnavailable
	} else if err != nil {
		return errors.New("keychain unavailable")
	}
	// Interactive security reads the encoded secret from stdin rather than argv.
	cmd := exec.Command("/usr/bin/security", "-i")
	line := "add-generic-password -s shiori-judge-" + service + " -a " + account + " -w " + base64.StdEncoding.EncodeToString([]byte(key)) + "\n"
	cmd.Stdin = strings.NewReader(line)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return errors.New("keychain write failed")
	}
	// security interactive mode can report command errors while exiting successfully.
	if strings.Contains(strings.ToLower(out.String()), "error") {
		return errors.New("keychain write failed")
	}
	value, err := (macKeychain{}).get(service, account)
	if err != nil || value != key {
		return errors.New("keychain write verification failed")
	}
	return nil
}
func (macKeychain) get(service, account string) (string, error) {
	cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", "shiori-judge-"+service, "-a", account, "-w")
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("keychain read failed")
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		return "", errors.New("invalid keychain value")
	}
	return string(b), nil
}
func (macKeychain) delete(service, account string) error {
	cmd := exec.Command("/usr/bin/security", "delete-generic-password", "-s", "shiori-judge-"+service, "-a", account)
	if err := cmd.Run(); err != nil {
		return errors.New("keychain delete failed")
	}
	return nil
}
