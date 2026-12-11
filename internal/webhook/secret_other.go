//go:build !darwin && !linux

package webhook

func secretLookupCommand(service string) (string, []string) { return "", nil }
