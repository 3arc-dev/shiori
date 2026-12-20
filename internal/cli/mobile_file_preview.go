package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/sys/unix"
)

const previewLimit = 1 << 20

type mobileFilePreview struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Data []byte `json:"data"`
}

func (c *commandLine) mobileFilePreviewMethod() socketapi.Handler {
	return handle(func(ctx context.Context, p struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}) (any, error) {
		parsed, _ := url.Parse(p.Path)
		if !domain.ValidThreadRef(p.ID) || p.Path == "" || strings.ContainsRune(p.Path, 0) || strings.Contains(p.Path, "://") || (parsed != nil && parsed.Scheme != "") {
			return nil, domain.Invalid("Invalid session ID or path")
		}
		var thread domain.Thread
		var projects []domain.Project
		err := c.store.Read(func(tx *state.Tx) error {
			id, err := tx.ResolveThreadID(p.ID)
			if err != nil {
				return err
			}
			projects, err = tx.Projects()
			if err != nil {
				return err
			}
			thread, err = tx.Get(id, projects)
			if deviceID := remote.CallerID(ctx); deviceID != "" && err == nil {
				return tx.ValidateRemoteAccess(thread, deviceID, domain.RemoteExecute)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		if thread.ReadOnly {
			return nil, domain.ErrReadOnly
		}
		// Compare the physical directories, but accept paths written through
		// either registered alias. Never resolve a symlink below a permitted root.
		type previewRoot struct{ alias, real string }
		var roots []previewRoot
		match := func(registered, active string) bool {
			real, err := filepath.EvalSymlinks(registered)
			if err != nil {
				return false
			}
			other, err := filepath.EvalSymlinks(active)
			if err != nil || real != other {
				return false
			}
			roots = append(roots, previewRoot{registered, real}, previewRoot{active, real}, previewRoot{real, real})
			return true
		}
		for _, project := range projects {
			if !match(project.Cwd, thread.Cwd) || project.AdditionalDirs == nil {
				continue
			}
			for _, dir := range *project.AdditionalDirs {
				for _, active := range thread.AdditionalDirs {
					match(dir, active)
				}
			}
		}
		path := p.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(thread.Cwd, path)
		}
		path = filepath.Clean(path)
		kind := previewKind(path)
		if kind == "" {
			return nil, fmt.Errorf("%w: this file format cannot be previewed", state.ErrRemoteForbidden)
		}
		// An explicitly registered nested root takes precedence over its
		// parent, including when the nested root is itself a symlink.
		var best previewRoot
		var relative string
		for _, root := range roots {
			rel, err := filepath.Rel(root.alias, path)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
				continue
			}
			if len(root.alias) > len(best.alias) {
				best, relative = root, rel
			}
		}
		if relative != "" {
			data, err := readPreview(best.real, relative)
			if err != nil {
				return nil, err
			}
			if kind == "text" && (!utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0) {
				return nil, domain.Invalid("File is not UTF-8 text")
			}
			return mobileFilePreview{Path: path, Kind: kind, Data: data}, nil
		}
		return nil, fmt.Errorf("%w: path is outside the allowed working directories", state.ErrRemoteForbidden)
	})
}

func previewKind(path string) string {
	name := strings.ToLower(filepath.Base(path))
	if strings.HasPrefix(name, ".env") {
		return ""
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return "image"
	case ".txt", ".md", ".markdown", ".go", ".swift", ".rs", ".rb", ".py", ".js", ".jsx", ".ts", ".tsx", ".css", ".html", ".htm", ".json", ".yaml", ".yml", ".toml", ".xml", ".sh", ".bash", ".zsh", ".c", ".h", ".cc", ".cpp", ".hpp", ".java", ".kt", ".sql", ".diff", ".patch", ".csv":
		return "text"
	}
	return ""
}

// Open every component relative to a directory descriptor. Symlinks are rejected,
// including when a component is replaced concurrently; FIFOs cannot block open.
func readPreview(root, rel string) ([]byte, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := append(strings.Split(strings.TrimPrefix(root, "/"), "/"), strings.Split(rel, "/")...)
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, openErr := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if openErr != nil {
			return nil, fmt.Errorf("%w: could not open the file", state.ErrRemoteForbidden)
		}
		fd = next
	}
	f := os.NewFile(uintptr(fd), "preview")
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: path does not refer to a regular file", state.ErrRemoteForbidden)
	}
	if info.Size() > previewLimit {
		return nil, domain.Invalid("File exceeds the 1 MiB limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, previewLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > previewLimit {
		return nil, domain.Invalid("File exceeds the 1 MiB limit")
	}
	return data, nil
}
