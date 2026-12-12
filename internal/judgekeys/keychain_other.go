//go:build !darwin

package judgekeys

type unavailableKeychain struct{}

func (unavailableKeychain) put(string, string, string) error   { return errUnavailable }
func (unavailableKeychain) get(string, string) (string, error) { return "", errUnavailable }
func (unavailableKeychain) delete(string, string) error        { return errUnavailable }
func platformKeychain() keychain                               { return unavailableKeychain{} }
