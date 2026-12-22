// Package prompts shares the exact review instructions with the Mac settings UI.
package prompts

import "embed"

//go:embed Templates/*.txt
var Templates embed.FS
