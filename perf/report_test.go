package perf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPercentile(t *testing.T) {
	values := []float64{5, 1, 3, 2, 4}
	if got := percentile(values, 0.5); got != 3 {
		t.Fatalf("median = %v, want 3", got)
	}
	if got := percentile(values, 0.95); got != 5 {
		t.Fatalf("p95 = %v, want 5", got)
	}
	if got := percentile(nil, 0.5); got != 0 {
		t.Fatalf("empty = %v", got)
	}
}

func TestWriteReport(t *testing.T) {
	dir := t.TempDir()
	conds := Conditions[:2]
	var results []RunResult
	for rep := 1; rep <= 2; rep++ {
		for _, c := range conds {
			for _, mode := range []Mode{PlainMode("cubic"), PlainMode("bbr"), ModeKCP} {
				rtt := 12.0
				switch mode {
				case PlainMode("bbr"):
					rtt = 15.0
				case ModeKCP:
					rtt = 18.0
				}
				results = append(results, RunResult{
					ClientResult: ClientResult{
						Condition:    c.ID,
						Mode:         string(mode),
						Repetition:   rep,
						RTTsMs:       []float64{rtt, rtt + 2, rtt + 4},
						AppBytesSent: 1 << 20,
						AppBytesRecv: 2 << 20,
						DurationMs:   10_000,
					},
					WireBytes: 5 << 20,
				})
			}
		}
	}
	opts := RunOptions{
		Scenarios:       conds,
		Workload:        DefaultWorkload(),
		FECData:         10,
		FECParity:       3,
		Parallel:        2,
		Commit:          "abc1234",
		CommitTime:      "2026-12-14 12:00 UTC",
		TCPCCs:          []string{"cubic", "bbr"},
		LossModel:       "bursty",
		LossCorrelation: 75,
	}
	if err := writeReport(dir, results, opts); err != nil {
		t.Fatalf("writeReport: %v", err)
	}
	for _, name := range []string{
		"report.md", "summary.md",
		"rtt-median.svg", "rtt-p95.svg", "rtt-s1.svg",
		"traffic-wire.svg", "traffic-overhead.svg", "throughput.svg",
	} {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.HasSuffix(name, ".svg") && !strings.Contains(string(body), "<svg") {
			t.Fatalf("%s is not SVG", name)
		}
		if strings.HasSuffix(name, ".svg") && !strings.Contains(string(body), "abc1234") {
			t.Fatalf("%s does not contain commit metadata", name)
		}
	}
	report, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(report)
	if !strings.Contains(text, "| S1") || !strings.Contains(text, "| kcp") {
		t.Fatalf("report table missing rows:\n%s", text)
	}
	summary, err := os.ReadFile(filepath.Join(dir, "summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(summary), "mc-gost synthetic performance") {
		t.Fatalf("summary missing title:\n%s", summary)
	}
}

func TestWorkloadValidate(t *testing.T) {
	w := DefaultWorkload()
	if err := w.Validate(); err != nil {
		t.Fatal(err)
	}
	w.Duration = time.Millisecond
	if err := w.Validate(); err == nil {
		t.Fatal("accepted too-short duration")
	}
}
