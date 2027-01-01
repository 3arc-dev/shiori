package cli

import (
	"fmt"
	"slices"
	"strings"
)

type options struct {
	args        []string
	values      map[string][]string
	flags       map[string]bool
	help        bool
	fast        *bool
	suggestNext *bool
	mode        string
}

func helpRequested(args []string) bool {
	return len(args) > 0 && (args[0] == "--help" || args[0] == "-h")
}

func parse(args []string, permittedValues, permittedFlags string) (options, error) {
	values := strings.Fields(permittedValues)
	flags := strings.Fields(permittedFlags)
	result := options{values: map[string][]string{}, flags: map[string]bool{}}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			result.args = append(result.args, args[index+1:]...)
			break
		}
		if arg == "--help" || arg == "-h" {
			result.help = true
			return result, nil
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			result.args = append(result.args, arg)
			continue
		}
		if arg == "-b" {
			arg = "--background"
		}
		key, value, assigned := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if key == "add-dir" {
			key = "additional-dir"
		}
		switch {
		case !assigned && slices.Contains(flags, key):
			result.flags[key] = true
			switch key {
			case "fast", "no-fast":
				fast := key == "fast"
				result.fast = &fast
			case "suggest-next", "no-suggest-next":
				suggestNext := key == "suggest-next"
				result.suggestNext = &suggestNext
			case "last", "all", "json":
				result.mode = key
			}
		case slices.Contains(values, key):
			if !assigned {
				index++
				if index >= len(args) || strings.HasPrefix(args[index], "--") {
					return result, fmt.Errorf("specify a value for %s", arg)
				}
				value = args[index]
			}
			if key == "provider" && value == "grok" {
				value = "cursor"
			}
			result.values[key] = append(result.values[key], value)
		default:
			return result, fmt.Errorf("unknown option: %s", arg)
		}
	}
	return result, nil
}

func (o options) flag(key string) bool { return o.flags[key] }
func (o options) has(key string) bool  { return len(o.values[key]) > 0 }
func (o options) get(key string) string {
	values := o.values[key]
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}
