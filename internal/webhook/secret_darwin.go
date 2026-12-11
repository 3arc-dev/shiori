package webhook

func secretLookupCommand(service string) (string, []string) {
	return "/usr/bin/security", []string{"find-generic-password", "-s", service, "-w"}
}
