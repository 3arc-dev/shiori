package runner

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestRunRejectsAGYOnJSONLPath(t *testing.T) {
	_, err := Run(context.Background(), Command{Provider: "agy"}, nil, func(Identity) error { return nil }, func(io.Reader) error { return nil })
	if !errors.Is(err, domain.ErrJSONLRunnerNotAGY) {
		t.Fatalf("agy error = %v", err)
	}
	if strings.Contains(err.Error(), "cannot be launched from the CLI") {
		t.Fatalf("stale agy message: %v", err)
	}
	_, err = Run(context.Background(), Command{Provider: "nope"}, nil, func(Identity) error { return nil }, func(io.Reader) error { return nil })
	if err == nil || errors.Is(err, domain.ErrJSONLRunnerNotAGY) || strings.Contains(err.Error(), "agy") {
		t.Fatalf("unknown provider error = %v", err)
	}
}
