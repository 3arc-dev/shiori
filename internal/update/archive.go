package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
)

const catalogURL = "https://raw.githubusercontent.com/" + release.Repository + "/main/releases/catalog-v1.json"

var errArchive = errors.New("invalid or damaged desktop archive")
var errFetch = errors.New("release download unavailable")

func fetch(ctx context.Context, url string, n int64, out io.Writer) error {
	client := http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Host != "release-assets.githubusercontent.com" && req.URL.Host != "objects.githubusercontent.com" {
			return errFetch
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return errFetch
	}
	res, err := client.Do(req)
	if err != nil {
		return errFetch
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > n {
		return errFetch
	}
	size, err := io.Copy(out, io.LimitReader(res.Body, n+1))
	if err != nil || size > n {
		return errFetch
	}
	return nil
}

func hashFile(name string, n int64) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	count, err := io.Copy(h, io.LimitReader(f, n+1))
	if err != nil || count != n {
		return "", errArchive
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Extract only into a new private sibling. Never honor archive owners, links or special bits.
func unpack(name, dest string, asset release.Asset) error {
	sum, err := hashFile(name, asset.Size)
	if err != nil || sum != asset.SHA256 {
		return errArchive
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]bool{}
	var expanded int64
	mac := asset.Target == "darwin-arm64"
	add := func(path string, mode fs.FileMode, size int64, r io.Reader) error {
		path = strings.TrimSuffix(path, "/")
		if mac {
			if path == "shiori.app" && mode.IsDir() {
				return nil
			}
			var ok bool
			path, ok = strings.CutPrefix(path, "shiori.app/")
			if !ok || path != "Contents" && !strings.HasPrefix(path, "Contents/") {
				return errArchive
			}
		} else if path != "bin" && path != "bin/shiori" && path != "bin/shiori-gtk" && path != "share" && !strings.HasPrefix(path, "share/") {
			return errArchive
		}
		if path == "." || !fs.ValidPath(path) || seen[path] || len(seen) >= 10000 || strings.Contains(path, "\\") || size < 0 || size > 1<<30-expanded {
			return errArchive
		}
		seen[path] = true
		expanded += size
		if mode.IsDir() {
			return root.MkdirAll(path, 0755)
		}
		if !mode.IsRegular() {
			return errArchive
		}
		if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		perm := fs.FileMode(0644)
		if mode&0111 != 0 {
			perm = 0755
		}
		f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if err != nil {
			return err
		}
		n, e := io.Copy(f, io.LimitReader(r, size+1))
		err = errors.Join(e, f.Chmod(perm), f.Sync(), f.Close())
		if n != size || err != nil {
			return errArchive
		}
		return nil
	}
	required := []string{"bin/shiori", "bin/shiori-gtk", "share/applications/dev._3arc.shiori.desktop", "share/shiori/Base16/catalog.json", "share/shiori/Mermaid/mermaid.min.js", "share/shiori/LICENSE", "share/icons/hicolor/1024x1024/apps/dev.3arc.shiori.png"}
	if mac {
		required = []string{"Contents/MacOS/shiori", "Contents/Resources/bin/shiori", "Contents/Resources/bin/shiori-auth", "Contents/Info.plist"}
		z, err := zip.OpenReader(name)
		if err != nil {
			return errArchive
		}
		defer z.Close()
		for _, item := range z.File {
			r, err := item.Open()
			if err != nil {
				return errArchive
			}
			err = add(item.Name, item.Mode(), int64(item.UncompressedSize64), r)
			r.Close()
			if err != nil {
				return err
			}
		}
	} else {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return errArchive
		}
		defer gz.Close()
		tr := tar.NewReader(io.LimitReader(gz, 1100<<20))
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil || h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg {
				return errArchive
			}
			if err = add(h.Name, h.FileInfo().Mode(), h.Size, tr); err != nil {
				return err
			}
		}
	}
	for _, path := range required {
		if fi, err := root.Stat(path); err != nil || !fi.Mode().IsRegular() {
			return errArchive
		}
	}
	return nil
}

func treeDigest(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %o ", rel, info.Mode())
		if d.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errArchive
		}
		digest, err := hashFile(name, info.Size())
		if err != nil {
			return err
		}
		io.WriteString(h, digest)
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}
