package state

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func BenchmarkHistorySync(b *testing.B) {
	for _, format := range []string{"plain", "gzip"} {
		b.Run(format, func(b *testing.B) {
			s, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			const owner = "22222222-2222-4222-8222-222222222222"
			const at = "2025-01-01T00:00:00.000Z"
			dir := s.historyDir(owner)
			if err := os.Mkdir(dir, 0700); err != nil {
				b.Fatal(err)
			}
			// Eight pages of interleaved small updates and larger event batches.
			var buf bytes.Buffer
			z, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
			m := Manifest{Owner: owner}
			write := func(id string, changes ...change) {
				seq := uint64(len(m.Batches) + 1)
				data, err := marshalLine(batch{version, owner, seq, id, at, changes})
				if err != nil {
					b.Fatal(err)
				}
				m.Batches = append(m.Batches, syncFixtureInfo(seq, data))
				if format == "gzip" && len(data) >= 4096 {
					buf.Reset()
					z.Reset(&buf)
					if _, err := z.Write(data); err != nil {
						b.Fatal(err)
					}
					if err := z.Close(); err != nil {
						b.Fatal(err)
					}
					data = buf.Bytes()
				}
				if err := os.WriteFile(filepath.Join(dir, fileName(seq)), data, 0600); err != nil {
					b.Fatal(err)
				}
			}
			for i := range 64 {
				id := fmt.Sprintf("11111111-1111-4111-8111-%012d", i)
				turn := fmt.Sprintf("33333333-3333-4333-8333-%012d", i)
				write(id, change{Kind: "create", Thread: &metadata{Title: "Review", Provider: "codex", CreatedAt: at}},
					change{Kind: "start", Start: &start{TurnID: turn, Prompt: "Review the changes", SentAt: at, Generation: 1}})
				for j := range 14 {
					text := "Checking the next file."
					if j%2 == 0 {
						text = strings.Repeat("Example output from the build and test suite.\n", 256)
					}
					write(id, change{Kind: "events", Events: []Event{
						{ID: fmt.Sprintf("e%d-%d", i, j), Value: domain.Event{"type": "text", "text": text}},
					}})
				}
				write(id, change{Kind: "finish", Finish: &End{TurnID: turn, Status: "completed"}})
			}
			m.HighWater = uint64(len(m.Batches))
			m.MaxSequence = m.HighWater
			scan := func(b *testing.B) {
				var page Manifest
				var after uint64
				for {
					page, err = s.HistoryManifest(b.Context(), owner, after, page.HighWater, page.MaxSequence)
					if err != nil || page.BlockedReason != "" || page.HighWater != m.HighWater {
						b.Fatal(err, page.Problem(), page.HighWater)
					}
					after += uint64(len(page.Batches))
					if !page.More {
						break
					}
				}
				if after != m.HighWater {
					b.Fatal(after)
				}
			}
			scan(b) // Warm replay before timing either operation.
			b.Run("Manifest", func(b *testing.B) {
				for b.Loop() {
					scan(b)
				}
			})
			b.Run("Compare", func(b *testing.B) {
				for b.Loop() {
					if missing, err := s.CompareHistory(b.Context(), owner, m); err != nil || len(missing) != 0 {
						b.Fatal(err, len(missing))
					}
				}
			})
		})
	}
}
