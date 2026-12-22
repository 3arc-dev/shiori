package runner

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
)

type ACPProcess struct {
	In     *os.File
	Out    *os.File
	Done   <-chan struct{}
	Stderr string // available after Done
	Err    error  // available after Done
}

// StartACP is for UI session management. The CLI runner rejects agy.
func StartACP(ctx context.Context, command Command, attach func(Identity) error) (*ACPProcess, error) {
	if domain.ProviderDisabled("agy") {
		return nil, domain.ProviderDisabledError("agy")
	}
	if command.Provider != "agy" || !domain.ValidModeForProvider("agy", command.PermissionMode) {
		return nil, errors.New("Invalid ACP execution settings")
	}
	if provider.Bin("agy") == "" {
		return nil, provider.ErrAgyEditor
	}
	in, input, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	p, err := startGated(ctx, command, []string{"_agy-child"}, in, attach)
	if p == nil {
		_ = input.Close()
		return nil, err
	}
	if err != nil {
		_ = input.Close()
		_ = p.stdout.Close()
		_, waitErr := p.wait(context.Background(), 0, 3*time.Second, 5*time.Second)
		return nil, errors.Join(err, waitErr)
	}
	done := make(chan struct{})
	acp := &ACPProcess{In: input, Out: p.stdout, Done: done}
	go func() {
		defer close(done)
		defer input.Close()
		acp.Stderr, acp.Err = p.wait(ctx, 0, 0, 2*time.Second)
	}()
	return acp, nil
}

// ACPChild is the gated exec helper, with no public arguments for a prompt or
// a session. It consumes the private descriptor sent by the UI core only.
func ACPChild(args []string) error {
	if len(args) != 0 {
		return errors.New("The internal ACP child does not accept arguments")
	}
	if domain.ProviderDisabled("agy") {
		return domain.ProviderDisabledError("agy")
	}
	command, err := readGate("agy")
	if err != nil {
		return err
	}
	if !domain.ValidModeForProvider("agy", command.PermissionMode) {
		return errors.New("Invalid ACP permission mode")
	}
	bin := provider.Bin("agy")
	if bin == "" {
		return provider.ErrAgyEditor
	}
	argv := []string{"acp", "--disable-telemetry"}
	switch domain.EffectivePermissionMode("agy", command.PermissionMode) {
	case "allow_all":
		argv = append(argv, "--sandbox", "--dangerously-skip-permissions")
	case "agy_turbo":
		argv = append(argv, "--dangerously-skip-permissions")
	}
	for _, dir := range command.AdditionalDirs {
		argv = append(argv, "--add-dir", dir)
	}
	return execProvider(bin, argv)
}
