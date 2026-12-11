package webhook

func secretLookupCommand(service string) (string, []string) {
	return "secret-tool", []string{"lookup", "service", service}
}
