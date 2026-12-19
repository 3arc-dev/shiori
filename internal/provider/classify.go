package provider

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

const maxErrorMessageRunes = 2000

// ExtractExitCode returns the process exit code from err, or 0 if none.
func ExtractExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 0
}

// ClassifyInput holds all signals available when a provider run terminates abnormally.
type ClassifyInput struct {
	Provider    string
	ExitCode    int
	EventError  string
	Stderr      string
	CommandErr  error
	Canceled    bool
	InternalErr bool
}

// Include localized provider errors and diagnostics from older Shiori versions.
var (
	usageLimitPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\busage[\s_-]*limit\b`),
		regexp.MustCompile(`(?i)\brate[\s_-]*limit`),
		regexp.MustCompile(`(?i)\btoo\s+many\s+requests\b`),
		regexp.MustCompile(`(?i)\bquota\s*(exceeded|reached|exhausted|limit)\b`),
		regexp.MustCompile(`(?i)\binsufficient[_\s]+quota\b`),
		regexp.MustCompile(`(?i)\bresource[_\s]+exhausted\b`),
		regexp.MustCompile(`(?i)\boverloaded[_\s]*error\b`),
		regexp.MustCompile(`(?i)\boverloaded\b`),
		regexp.MustCompile(`(?i)\byou['’]?ve\s+hit\s+your\s+(usage\s+)?limit\b`),
		regexp.MustCompile(`(?i)\bcredit\s+balance\s+is\s+too\s+low\b`),
		regexp.MustCompile(`(?i)\bbilling\s+hard\s+limit\b`),
		regexp.MustCompile(`(?i)\bspending\s+cap\b`),
		regexp.MustCompile(`(?i)\bfree\s+trial.*limit\b`),
		regexp.MustCompile(`(?i)\bhttp\s*429\b|\bstatus[:\s]+429\b|\berror\s*429\b|\b429\s+too\s+many\b`),
		regexp.MustCompile("\u4f7f\u7528\u91cf.{0,8}(\u4e0a\u9650|\u5236\u9650|\u5207\u308c)|\u30ec\u30fc\u30c8.{0,4}(\u4e0a\u9650|\u5236\u9650)"),
	}

	authPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bunauthorized\b`),
		regexp.MustCompile(`(?i)\bunauthenticated\b`),
		regexp.MustCompile(`(?i)\bauthentication\s*(failed|error|required|expired)\b`),
		regexp.MustCompile(`(?i)\bauth[_\s]*error\b`),
		regexp.MustCompile(`(?i)\binvalid[\s_-]*api[\s_-]*key\b`),
		regexp.MustCompile(`(?i)\bapi[\s_-]*key\b.*(invalid|missing|expired|required|not\s+set)`),
		regexp.MustCompile(`(?i)\bnot\s+(logged|signed)\s+in\b`),
		regexp.MustCompile(`(?i)\blogin\s+required\b`),
		regexp.MustCompile(`(?i)\bplease\s+log\s*in\b|\bplease\s+sign\s+in\b`),
		regexp.MustCompile(`(?i)\brun\s+['"` + "`" + `]?(codex|claude|cursor-agent|agent|grok|agy|pi)\s+login\b`),
		regexp.MustCompile(`(?i)\b(access|refresh|oauth|auth)?\s*token\s*(expired|invalid|revoked)\b`),
		regexp.MustCompile(`(?i)\bsession\s+expired\b`),
		regexp.MustCompile(`(?i)\bmissing\s+(credentials|api\s*key|auth)\b`),
		regexp.MustCompile(`(?i)\bhttp\s*401\b|\bstatus[:\s]+401\b|\berror\s*401\b|\b401\s+unauthorized\b`),
		regexp.MustCompile("\u8a8d\u8a3c.{0,8}(\u5931\u6557|\u5207\u308c|\u30a8\u30e9\u30fc|\u304c\u5fc5\u8981)|\u30ed\u30b0\u30a4\u30f3.{0,6}(\u5fc5\u8981|\u3057\u3066\u304f\u3060\u3055\u3044)"),
	}

	sandboxPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bpermission\s+denied\b`),
		regexp.MustCompile(`(?i)\boperation\s+not\s+permitted\b`),
		regexp.MustCompile(`(?i)\b(blocked|denied|rejected)\s+by\s+sandbox\b`),
		regexp.MustCompile(`(?i)\bsandbox\s*(violation|denied|error|restriction|blocked)\b`),
		regexp.MustCompile(`(?i)\bread-?only\s+file\s*system\b`),
		regexp.MustCompile(`(?i)\bnot\s+allowed\s+in\s+read-?only\b`),
		regexp.MustCompile(`(?i)\btool\b.*\b(denied|not\s+allowed|disallowed)\b`),
		regexp.MustCompile(`(?i)\bdisallowed\s+tool\b`),
		regexp.MustCompile(`(?i)\bEACCES\b|\bEPERM\b`),
		regexp.MustCompile(`(?i)\bapproval_policy\b.*\b(denied|rejected)\b`),
		regexp.MustCompile("\u6a29\u9650.{0,6}(\u62d2\u5426|\u4e0d\u8db3|\u3042\u308a\u307e\u305b\u3093)|\u30b5\u30f3\u30c9\u30dc\u30c3\u30af\u30b9"),
	}

	networkPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bECONNREFUSED\b|\bECONNRESET\b|\bETIMEDOUT\b|\bENOTFOUND\b|\bEAI_AGAIN\b|\bEHOSTUNREACH\b|\bENETUNREACH\b`),
		regexp.MustCompile(`(?i)\bconnection\s+(refused|reset|closed|timed\s*out|failed)\b`),
		regexp.MustCompile(`(?i)\bnetwork\s*(error|unreachable|timeout|failure)\b`),
		regexp.MustCompile(`(?i)\bno\s+such\s+host\b`),
		regexp.MustCompile(`(?i)\bdial\s+tcp\b`),
		regexp.MustCompile(`(?i)\bsocket\s+hang\s+up\b`),
		regexp.MustCompile(`(?i)\bfetch\s+failed\b`),
		regexp.MustCompile(`(?i)\b(request\s+)?timed\s*out\b|\btimeout\b`),
		regexp.MustCompile(`(?i)\b(tls|ssl|x509|certificate)\b.*(error|failed|verify|unknown|expired|handshake)`),
		regexp.MustCompile(`(?i)\bdns\b.*(error|failed|lookup|resolve)`),
		regexp.MustCompile(`(?i)\b(502\s+bad\s+gateway|503\s+service\s+unavailable|504\s+gateway\s+timeout)\b`),
		regexp.MustCompile("\u30bf\u30a4\u30e0\u30a2\u30a6\u30c8|\u30cd\u30c3\u30c8\u30ef\u30fc\u30af.{0,6}(\u30a8\u30e9\u30fc|\u969c\u5bb3)|\u63a5\u7d9a.{0,6}(\u62d2\u5426|\u5931\u6557|\u5207\u65ad)"),
	}

	canceledPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bcancelled\b|\bcanceled\b`),
		regexp.MustCompile(`(?i)\baborted\s+by\s+user\b|\brequest\s+was\s+aborted\b|\buser\s+interrupted\b`),
		regexp.MustCompile(`(?i)\bsignal:\s*(interrupt|terminated)\b`),
		regexp.MustCompile("\u4e2d\u65ad|\u30ad\u30e3\u30f3\u30bb\u30eb"),
	}

	internalPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bexecutable\s+file\s+not\s+found\b`),
		regexp.MustCompile("Failed to save output"),
		regexp.MustCompile("\u51fa\u529b\u306e\u4fdd\u5b58\u306b\u5931\u6557\u3057\u307e\u3057\u305f"),
		regexp.MustCompile("Failed to send request to agy"),
		regexp.MustCompile("agy \u3078\u306e\u9001\u4fe1\u306b\u5931\u6557\u3057\u307e\u3057\u305f"),
		regexp.MustCompile("agy returned an invalid session ID"),
		regexp.MustCompile("agy \u304c\u4e0d\u6b63\u306a\u30bb\u30c3\u30b7\u30e7\u30f3 ID \u3092\u8fd4\u3057\u307e\u3057\u305f"),
		regexp.MustCompile("agy reused a pending permission request ID"),
		regexp.MustCompile("agy \u304c\u56de\u7b54\u5f85\u3061\u306e\u6a29\u9650\u8981\u6c42 ID \u3092\u518d\u5229\u7528\u3057\u307e\u3057\u305f"),
		regexp.MustCompile("agy ACP session ended"),
		regexp.MustCompile("agy ACP \u306e\u901a\u4fe1\u304c\u7d42\u4e86\u3057\u307e\u3057\u305f"),
		regexp.MustCompile("Could not verify the child process group"),
		regexp.MustCompile("\u5b50\u306e\u30d7\u30ed\u30bb\u30b9\u30b0\u30eb\u30fc\u30d7\u3092\u7167\u5408\u3067\u304d\u307e\u305b\u3093"),
		regexp.MustCompile("Provider launch was denied"),
		regexp.MustCompile(`daemon\.providerEnvFile`),
		regexp.MustCompile("\u30d7\u30ed\u30d0\u30a4\u30c0\u30fc\u306e\u8d77\u52d5\u304c\u8a31\u53ef\u3055\u308c\u307e\u305b\u3093\u3067\u3057\u305f"),
		regexp.MustCompile("Internal launch requires an inherited permission pipe"),
		regexp.MustCompile("\u5185\u90e8\u8d77\u52d5\u306b\u306f\u7d99\u627f\u3055\u308c\u305f\u8a31\u53ef\u30d1\u30a4\u30d7\u304c\u5fc5\u8981\u3067\u3059"),
	}

	providerErrorPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bmodel[_\s-]*not[_\s-]*found\b`),
		regexp.MustCompile(`(?i)\b(invalid|unknown|unsupported)\s+(model|option|flag|argument|parameter)\b`),
		regexp.MustCompile(`(?i)\bmodel\b.*(not\s+found|does\s+not\s+exist|not\s+supported|unavailable)`),
		regexp.MustCompile(`(?i)\bunrecognized\s+(option|flag|argument)\b`),
		regexp.MustCompile(`(?i)\bunexpected\s+argument\b`),
		regexp.MustCompile(`(?i)\binvalid[_\s-]*request[_\s-]*error\b`),
		regexp.MustCompile(`(?i)\b(bad\s+request|internal[_\s-]*server[_\s-]*error|server[_\s-]*error|api[_\s-]*error)\b`),
		regexp.MustCompile(`(?i)\b(context[_\s-]*length[_\s-]*exceeded|maximum\s+context\s+length|prompt\s+is\s+too\s+long)\b`),
		regexp.MustCompile(`(?i)\bcontent[_\s-]*filter\b`),
		regexp.MustCompile(`(?i)\bhttp\s*(400|404|422|500)\b|\bstatus[:\s]+(400|404|422|500)\b`),
		regexp.MustCompile("This version of agy does not support image input"),
		regexp.MustCompile("\u3053\u306e agy \u306f\u753b\u50cf\u5165\u529b\u306b\u5bfe\u5fdc\u3057\u3066\u3044\u307e\u305b\u3093"),
	}

	isoTimestampPattern = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})\b`)
	resetPhrasePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:try\s+again\s+at|resets?\s+at|reset\s+time[:\s]+)\s*([A-Za-z0-9,.:/+\- ]{3,64}?)(?:\.|;|\n|$)`),
		regexp.MustCompile(`(?i)\bresets?\s+(\d{1,2}(?::\d{2})?\s*(?:am|pm)(?:\s*\([^)]+\))?)(?:\.|;|\n|$)`),
		regexp.MustCompile(`(?i)\bresets?\s+([A-Z][a-z]{2,8}\s+\d{1,2}(?:st|nd|rd|th)?(?:,\s*\d{4})?(?:,?\s+\d{1,2}(?::\d{2})?\s*(?:am|pm))?(?:\s*\([^)]+\)|\s+[A-Z]{2,5})?)(?:\.|;|\n|$)`),
		regexp.MustCompile(`(?i)(?:try\s+again\s+in|retry\s+after|wait)\s+([0-9]+\s*(?:seconds?|secs?|s|minutes?|mins?|m|hours?|hrs?|h|days?|d)(?:\s+[0-9]+\s*(?:seconds?|secs?|s|minutes?|mins?|m))?)`),
	}
)

// ClassifyError classifies a failed or canceled provider run into a structured RunError.
// It uses the trimmed provider message unless a specific recovery message applies.
func ClassifyError(in ClassifyInput) domain.RunError {
	message := buildErrorMessage(in)

	if in.InternalErr {
		return domain.RunError{Kind: domain.ErrorKindInternal, Message: message}
	}
	if in.Canceled {
		return domain.RunError{Kind: domain.ErrorKindCanceled, Message: message}
	}

	combined := combineSignals(in.EventError, in.Stderr, in.CommandErr)
	if in.Provider == "codex" && strings.Contains(combined, "already has an active writer") {
		return domain.RunError{
			Kind:    domain.ErrorKindProviderError,
			Message: "Another Codex process has this thread open for writing. Wait for any active work to finish, then quit the app holding the thread (such as ChatGPT) or close the other Codex session and retry in Shiori.",
		}
	}
	if in.Provider == "cursor" && cursorMissingSession(combined) {
		return domain.RunError{
			Kind:    domain.ErrorKindProviderError,
			Message: cursorMissingSessionMessage(message),
		}
	}
	kind := classifyText(combined, in.ExitCode)

	var resetAt string
	if kind == domain.ErrorKindUsageLimit {
		resetAt = ExtractResetAt(combined)
	}
	if in.Provider == "cursor" && kind == domain.ErrorKindAuth && os.Getenv("SHIORI_DAEMON") == "1" && cursorShellAuth(message) {
		message = cursorDaemonAuthMessage(message)
	}
	return domain.RunError{
		Kind:    kind,
		Message: message,
		ResetAt: resetAt,
	}
}

func cursorMissingSession(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "no session found with id")
}

const cursorMissingSessionHint = "This Grok Build session could not be resumed by the unified `grok` CLI (legacy `cursor-agent` sessions cannot be resumed directly by `grok` 2.x). Your Shiori history is preserved; start a new session or use handoff to continue with recent context."

func cursorMissingSessionMessage(message string) string {
	if strings.Contains(message, "legacy `cursor-agent` sessions cannot be resumed") {
		return message
	}
	if message == "" {
		return cursorMissingSessionHint
	}
	return message + "\n" + cursorMissingSessionHint
}

func cursorShellAuth(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "authentication required") ||
		strings.Contains(message, "XAI_API_KEY") ||
		strings.Contains(message, "GROK_BUILD_API_KEY") ||
		strings.Contains(message, "CURSOR_API_KEY") ||
		strings.Contains(lower, "not logged in") ||
		strings.Contains(lower, "not signed in") ||
		strings.Contains(lower, "grok login") ||
		strings.Contains(lower, "agent login")
}

const cursorDaemonAuthHint = "The Shiori daemon does not inherit your shell environment, so XAI_API_KEY or CURSOR_API_KEY set in a terminal is not available. Run `grok login` to store Grok Build credentials for this user, or set daemon.providerEnvFile in local/config.json to an absolute path of a mode 0600 file containing allowlisted provider variables. Do not put secrets in the LaunchAgent plist."

func cursorDaemonAuthMessage(message string) string {
	if strings.Contains(message, "does not inherit your shell environment") {
		return message
	}
	if message == "" {
		return cursorDaemonAuthHint
	}
	return message + "\n" + cursorDaemonAuthHint
}

func classifyText(text string, exitCode int) domain.ErrorKind {
	switch {
	case matchAny(text, usageLimitPatterns):
		return domain.ErrorKindUsageLimit
	case matchAny(text, authPatterns):
		return domain.ErrorKindAuth
	case matchAny(text, sandboxPatterns):
		return domain.ErrorKindSandbox
	case matchAny(text, networkPatterns):
		return domain.ErrorKindNetwork
	case matchAny(text, internalPatterns):
		return domain.ErrorKindInternal
	case matchAny(text, canceledPatterns):
		return domain.ErrorKindCanceled
	case matchAny(text, providerErrorPatterns):
		return domain.ErrorKindProviderError
	case exitCode == 130 || exitCode == 143:
		return domain.ErrorKindCanceled
	case exitCode == 127:
		return domain.ErrorKindInternal
	default:
		return domain.ErrorKindUnknown
	}
}

// ExtractResetAt extracts a quota/rate-limit reset timestamp or duration hint if present.
func ExtractResetAt(text string) string {
	if m := isoTimestampPattern.FindString(text); m != "" {
		return m
	}
	for _, pat := range resetPhrasePatterns {
		if m := pat.FindStringSubmatch(text); len(m) > 1 {
			candidate := strings.TrimSpace(strings.TrimRight(m[1], ".,;"))
			if strings.Count(candidate, ")") > strings.Count(candidate, "(") {
				candidate = strings.TrimRight(candidate, ")")
			}
			if candidate != "" {
				return candidate
			}
		}
	}
	return ""
}

func matchAny(text string, patterns []*regexp.Regexp) bool {
	if text == "" {
		return false
	}
	for _, p := range patterns {
		if p.MatchString(text) {
			return true
		}
	}
	return false
}

func combineSignals(eventErr, stderr string, commandErr error) string {
	parts := make([]string, 0, 3)
	if s := strings.TrimSpace(eventErr); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(stderr); s != "" {
		parts = append(parts, s)
	}
	if commandErr != nil {
		if s := strings.TrimSpace(commandErr.Error()); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func buildErrorMessage(in ClassifyInput) string {
	ev := strings.TrimSpace(in.EventError)
	se := trimTail(in.Stderr, maxErrorMessageRunes)
	var parts []string
	if ev != "" {
		parts = append(parts, ev)
		if se != "" && !strings.Contains(ev, se) && !strings.Contains(se, ev) {
			parts = append(parts, se)
		}
	} else if se != "" {
		parts = append(parts, se)
	} else if in.CommandErr != nil {
		if in.Provider != "" {
			parts = append(parts, "Failed to run "+in.Provider+": "+in.CommandErr.Error())
		} else {
			parts = append(parts, in.CommandErr.Error())
		}
	}
	return trimTail(strings.Join(parts, "\n"), maxErrorMessageRunes)
}

func trimTail(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > limit {
		runes = runes[len(runes)-limit:]
	}
	return string(runes)
}
