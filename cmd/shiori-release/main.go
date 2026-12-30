// Command shiori-release signs reviewed files offline. It has no publishing capability.
package main

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 2 && args[0] == "validate-tag" && release.ValidTag(args[1]) {
		return nil
	}
	if len(args) < 3 || args[0] != "catalog" && args[0] != "checksums" {
		return errors.New("usage: shiori-release validate-tag TAG | (catalog|checksums) FILE PRIVATE_KEY.pem [SECOND_KEY.pem]")
	}
	data, err := os.ReadFile(args[1])
	if err != nil || len(data) == 0 || len(data) > release.MaxCatalog {
		return errors.New("cannot read signing input")
	}
	if args[0] == "catalog" {
		var catalog release.Catalog
		if err = catalog.Parse(data, time.Now()); err != nil {
			return err
		}
	}
	if args[0] == "checksums" {
		valid := regexp.MustCompile(`^[0-9a-f]{64}  ([A-Za-z0-9][A-Za-z0-9._-]*)$`)
		seen := map[string]bool{}
		if data[len(data)-1] != '\n' {
			return errors.New("missing final newline")
		}
		for _, line := range strings.Split(string(data[:len(data)-1]), "\n") {
			m := valid.FindStringSubmatch(line)
			if m == nil || seen[m[1]] {
				return errors.New("invalid or duplicate checksum entry")
			}
			seen[m[1]] = true
		}
	}
	if len(args) > 4 {
		return errors.New("expected one or two signing keys")
	}
	var signatures []release.Signature
	for _, name := range args[2:] {
		key, err := readKey(name)
		if err != nil {
			return err
		}
		pub := key.Public().(ed25519.PublicKey)
		id := release.Digest(pub)
		if len(signatures) > 0 && signatures[0].KeyID == id {
			return errors.New("duplicate signing key")
		}
		fmt.Fprintf(os.Stderr, "public pin %s (SHA-256 %s)\n", base64.StdEncoding.EncodeToString(pub), id)
		signatures = append(signatures, release.Signature{KeyID: id, Value: ed25519.Sign(key, data)})
	}
	var result any = signatures
	if args[0] == "catalog" {
		result = release.Envelope{Payload: data, Signatures: signatures}
	}
	return json.MarshalWrite(os.Stdout, result)
}
func readKey(name string) (ed25519.PrivateKey, error) {
	bad := errors.New("expected a private mode-0600 Ed25519 PKCS#8 PEM file")
	f, err := os.Open(name)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return nil, bad
	}
	data, err := io.ReadAll(io.LimitReader(f, 4096))
	block, _ := pem.Decode(data)
	if err != nil || block == nil || block.Type != "PRIVATE KEY" {
		return nil, bad
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok {
		return nil, bad
	}
	return key, nil
}
