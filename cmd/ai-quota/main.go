package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
)

func main() {
	tools := app.QuotaTools()
	only := flag.String("only", strings.Join(tools, ","), "comma-separated tools to include")
	skip := flag.String("skip", "", "comma-separated tools to exclude")
	asJSON := flag.Bool("json", false, "print JSON")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected arguments")
		os.Exit(2)
	}
	include, exclude := strings.Split(*only, ","), strings.Split(*skip, ",")
	for _, name := range slices.Concat(include, exclude) {
		if name != "" && !slices.Contains(tools, name) {
			fmt.Fprintln(os.Stderr, "invalid argument: unknown tool")
			os.Exit(2)
		}
	}
	selected := slices.DeleteFunc(tools, func(name string) bool { return !slices.Contains(include, name) || slices.Contains(exclude, name) })
	rows := app.CollectQuota(context.Background(), selected, "")
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rows); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "Tool\tWindow\tRemaining\tTime left\tReset (local)\tNote")
	now := time.Now()
	for _, r := range rows {
		reset := "-"
		if r.Reset != nil {
			mins := max(0, int(math.Ceil(r.Reset.Sub(now).Seconds()))/60)
			relative := fmt.Sprintf("%dh%dm", mins/60, mins%60)
			if mins >= 1440 {
				relative = fmt.Sprintf("%dd%dh", mins/1440, mins%1440/60)
			}
			reset = fmt.Sprintf("%s (in %s)", r.Reset.Format("2006-01-02 15:04"), relative)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Tool, r.Window, percent(r.Remaining), percent(r.TimeLeft), reset, r.Note)
	}
	w.Flush()
}

func percent(n *float64) string {
	if n == nil {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", math.Round(*n*10)/10)
}
