package provider

import (
	"errors"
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
		regexp.MustCompile(`使用量.{0,8}(上限|制限|切れ)|レート.{0,4}(上限|制限)`),
	}

	authPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bunauthorized\b`),
		regexp.MustCompile(`(?i)\bunauthenticated\b`),
		regexp.MustCompile(`(?i)\bauthentication\s*(failed|error|required|expired)\b`),
		regexp.MustCompile(`(?i)\bauth[_\s]*error\b`),
		regexp.MustCompile(`(?i)\binvalid[\s_-]*api[\s_-]*key\b`),
		regexp.MustCompile(`(?i)\bapi[\s_-]*key\b.*(invalid|missing|expired|required|not\s+set)`),
		regexp.MustCompile(`(?i)\bnot\s+logged\s+in\b`),
		regexp.MustCompile(`(?i)\blogin\s+required\b`),
		regexp.MustCompile(`(?i)\bplease\s+log\s*in\b|\bplease\s+sign\s+in\b`),
		regexp.MustCompile(`(?i)\brun\s+['"` + "`" + `]?(codex|claude|cursor-agent|agent|agy|pi)\s+login\b`),
		regexp.MustCompile(`(?i)\b(access|refresh|oauth|auth)?\s*token\s*(expired|invalid|revoked)\b`),
		regexp.MustCompile(`(?i)\bsession\s+expired\b`),
		regexp.MustCompile(`(?i)\bmissing\s+(credentials|api\s*key|auth)\b`),
		regexp.MustCompile(`(?i)\bhttp\s*401\b|\bstatus[:\s]+401\b|\berror\s*401\b|\b401\s+unauthorized\b`),
		regexp.MustCompile(`認証.{0,8}(失敗|切れ|エラー|が必要)|ログイン.{0,6}(必要|してください)`),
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
		regexp.MustCompile(`権限.{0,6}(拒否|不足|ありません)|サンドボックス`),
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
		regexp.MustCompile(`タイムアウト|ネットワーク.{0,6}(エラー|障害)|接続.{0,6}(拒否|失敗|切断)`),
	}

	canceledPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bcancelled\b|\bcanceled\b`),
		regexp.MustCompile(`(?i)\baborted\s+by\s+user\b|\brequest\s+was\s+aborted\b|\buser\s+interrupted\b`),
		regexp.MustCompile(`(?i)\bsignal:\s*(interrupt|terminated)\b`),
		regexp.MustCompile(`中断|キャンセル`),
	}

	internalPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bexecutable\s+file\s+not\s+found\b`),
		regexp.MustCompile(`出力の保存に失敗しました`),
		regexp.MustCompile(`agy への送信に失敗しました`),
		regexp.MustCompile(`agy が不正なセッション ID を返しました`),
		regexp.MustCompile(`agy が回答待ちの権限要求 ID を再利用しました`),
		regexp.MustCompile(`agy ACP の通信が終了しました`),
		regexp.MustCompile(`子のプロセスグループを照合できません`),
		regexp.MustCompile(`プロバイダーの起動が許可されませんでした`),
		regexp.MustCompile(`内部起動には継承された許可パイプが必要です`),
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
		regexp.MustCompile(`この agy は画像入力に対応していません`),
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
// It always preserves the original provider error message (trimmed to a safe length).
func ClassifyError(in ClassifyInput) domain.RunError {
	message := buildErrorMessage(in)

	if in.InternalErr {
		return domain.RunError{Kind: domain.ErrorKindInternal, Message: message}
	}
	if in.Canceled {
		return domain.RunError{Kind: domain.ErrorKindCanceled, Message: message}
	}

	combined := combineSignals(in.EventError, in.Stderr, in.CommandErr)
	kind := classifyText(combined, in.ExitCode)

	var resetAt string
	if kind == domain.ErrorKindUsageLimit {
		resetAt = ExtractResetAt(combined)
	}
	return domain.RunError{
		Kind:    kind,
		Message: message,
		ResetAt: resetAt,
	}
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
			parts = append(parts, in.Provider+" の実行に失敗しました: "+in.CommandErr.Error())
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
