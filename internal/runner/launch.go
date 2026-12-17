package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"golang.org/x/sys/unix"
)

// Command carries structured inputs to the gated child. The child reconstructs
// the arguments for a CLI provider before replacing itself with that provider.
type Command struct {
	Provider        string
	Cwd             string
	AdditionalDirs  []string
	Model           *string
	Effort          *string
	SessionID       *string
	Fast            bool
	PermissionMode  string
	ImagePaths      []string
	AppServer       bool
	DraftMCP        *DraftMCPServer `json:",omitempty"`
	DraftMCPPath    string          `json:",omitempty"`
	ApprovalHook    *ApprovalHook   `json:",omitempty"`
	AllowedMCPTools []string        `json:",omitempty"`
	Prompt          string          `json:"-"`
	Env             []string        `json:"-"`
}

const stderrTailLimit = 16 * 1024
const stderrBytesLimit = 4 * stderrTailLimit

var ErrReapUnconfirmed = errors.New("Could not confirm that the child process was reaped")

func cliProvider(name string) bool {
	return domain.CLIProvider(name)
}

func providerStdin(command Command, images [][]byte) (io.Reader, error) {
	if command.Provider == "claude" && len(images) > 0 {
		content := make([]map[string]any, 0, len(images)+1)
		for _, image := range images {
			content = append(content, map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": "image/jpeg",
					"data":       base64.StdEncoding.EncodeToString(image),
				},
			})
		}
		if command.Prompt != "" {
			content = append(content, map[string]any{
				"type": "text",
				"text": command.Prompt,
			})
		}
		payload := map[string]any{
			"type": "user",
			"message": map[string]any{
				"role":    "user",
				"content": content,
			},
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return strings.NewReader(string(data) + "\n"), nil
	}
	prompt := command.Prompt
	if command.Provider == "cursor" && len(command.ImagePaths) > 0 {
		var b strings.Builder
		if prompt != "" {
			b.WriteString(prompt)
			b.WriteString("\n\n")
		}
		b.WriteString("Attached image files:\n")
		for _, path := range command.ImagePaths {
			b.WriteString("- ")
			b.WriteString(path)
			b.WriteByte('\n')
		}
		prompt = b.String()
	}
	return strings.NewReader(prompt), nil
}

// Run records the child identity via attach before permitting exec.
func Run(ctx context.Context, command Command, images [][]byte, attach func(Identity) error, read func(io.Reader) error) (string, error) {
	if command.Provider == "agy" {
		return "", domain.ErrJSONLRunnerNotAGY
	}
	if !cliProvider(command.Provider) {
		return "", fmt.Errorf("unsupported provider %q for the JSONL runner", command.Provider)
	}
	cleanup, err := prepareDraftMCP(&command)
	if err != nil {
		return "", err
	}
	defer cleanup()
	if len(images) > 0 {
		dir, err := os.MkdirTemp("", "shiori-images-*")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		// Nest image files one level deeper so their parent directory never shares
		// the same parent as a workspace under /tmp (rejected by unified grok --add-dir).
		imageDir := filepath.Join(dir, "attachments")
		if err := os.Mkdir(imageDir, 0700); err != nil {
			return "", err
		}
		for index, image := range images {
			path := filepath.Join(imageDir, "image-"+strconv.Itoa(index+1)+".jpg")
			if err := os.WriteFile(path, image, 0600); err != nil {
				return "", err
			}
			command.ImagePaths = append(command.ImagePaths, path)
		}
	}
	stdin, err := providerStdin(command, images)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p, err := startGated(ctx, command, []string{"_provider-child", command.Provider}, stdin, attach)
	if p == nil {
		return "", err
	}
	defer p.stdout.Close()
	readDone := make(chan error, 1)
	go func() {
		err := read(p.stdout)
		if err != nil {
			cancel()
		}
		readDone <- err
	}()
	stderr, waitErr := p.wait(ctx, syscall.SIGINT, 2*time.Second, 3*time.Second)
	return stderr, errors.Join(err, <-readDone, waitErr, ctx.Err())
}

type gatedProcess struct {
	cmd      *exec.Cmd
	stdout   *os.File
	stderr   *os.File
	exited   <-chan error
	identity Identity
}

func startGated(ctx context.Context, command Command, args []string, stdin io.Reader, attach func(Identity) error) (*gatedProcess, error) {
	gateR, gateW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer gateR.Close()
	defer gateW.Close()
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer stdoutW.Close()
	stderr, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	defer stderrW.Close()
	fail := func(err error) (*gatedProcess, error) {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	cmd := exec.Command(executable, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = command.Cwd, command.Env, stdin
	cmd.Stdout, cmd.Stderr = stdoutW, stderrW
	cmd.ExtraFiles = []*os.File{gateR}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	_ = gateR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()
	exited, err := watchExit(cmd.Process.Pid)
	if err != nil {
		_ = gateW.Close()
		return fail(errors.Join(err, cmd.Wait()))
	}
	p := &gatedProcess{cmd: cmd, stdout: stdout, stderr: stderr, exited: exited}
	p.identity, err = Identify(cmd.Process.Pid)
	if err == nil && !validGroup(p.identity) {
		p.identity, err = Identity{}, errors.New("Could not verify the child process group")
	}
	if err == nil {
		err = attach(p.identity)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = json.NewEncoder(gateW).Encode(command)
	}
	return p, err
}

func (p *gatedProcess) wait(ctx context.Context, first syscall.Signal, term, kill time.Duration) (string, error) {
	defer p.stderr.Close()
	tail := &tailBuffer{}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(tail, p.stderr)
	}()
	stopErr := waitGroup(ctx, p.identity, p.exited, first, term, kill)
	deadline := time.Now().Add(2 * time.Second)
	_ = p.stdout.SetReadDeadline(deadline)
	_ = p.stderr.SetReadDeadline(deadline)
	var waitErr error
	if errors.Is(stopErr, ErrReapUnconfirmed) {
		go func() { _ = p.cmd.Wait() }()
	} else {
		waitErr = p.cmd.Wait()
	}
	<-stderrDone
	return tail.String(), errors.Join(stopErr, waitErr)
}

func ProviderChild(args []string) error {
	if len(args) != 1 || !cliProvider(args[0]) {
		return errors.New("The internal provider child supports only codex, pi, claude, and cursor")
	}
	command, err := readGate(args[0])
	if err != nil {
		return err
	}
	bin, argv, err := provider.Command(command.Provider, command.Cwd, command.AdditionalDirs,
		command.Model, command.Effort, command.SessionID, command.Fast, command.PermissionMode, command.ImagePaths)
	if err != nil {
		return err
	}
	if command.AppServer {
		if command.Provider != "codex" {
			return errors.New("Only codex supports app-server mode")
		}
		argv = []string{"app-server"}
	}
	argv, err = draftMCPArgs(command, argv)
	if err != nil {
		return err
	}
	if command.Provider == "claude" && command.ApprovalHook != nil {
		settings, err := command.ApprovalHook.claudeSettings()
		if err != nil {
			return err
		}
		argv = append(argv, "--settings", settings)
	}
	return execProvider(bin, argv)
}

func readGate(provider string) (Command, error) {
	gate, err := OpenInheritedPipe(3)
	if err != nil {
		return Command{}, err
	}
	defer gate.Close()
	var command Command
	if err := json.NewDecoder(gate).Decode(&command); err != nil || command.Provider != provider {
		return Command{}, errors.New("Provider launch was denied")
	}
	return command, nil
}

// OpenInheritedPipe rejects descriptors opened by the Go runtime itself.
func OpenInheritedPipe(fd uintptr) (*os.File, error) {
	flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
	var stat unix.Stat_t
	if err != nil || flags&unix.FD_CLOEXEC != 0 || unix.Fstat(int(fd), &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, errors.New("Internal launch requires an inherited permission pipe")
	}
	unix.CloseOnExec(int(fd))
	return os.NewFile(fd, "shiori launch pipe"), nil
}

func execProvider(bin string, argv []string) error {
	path, err := exec.LookPath(bin)
	if err != nil {
		return err
	}
	return syscall.Exec(path, append([]string{bin}, argv...), os.Environ())
}

type tailBuffer struct {
	b []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > stderrBytesLimit {
		t.b = t.b[len(t.b)-stderrBytesLimit:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	runes := []rune(string(t.b))
	if len(runes) > stderrTailLimit {
		runes = runes[len(runes)-stderrTailLimit:]
	}
	return string(runes)
}
