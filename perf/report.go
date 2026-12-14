package perf

import (
	"fmt"
	"html"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type modeStat struct {
	rtts       []float64
	missed     int
	appBytes   int64
	wireBytes  int64
	durationMs int64
	runs       int
	failures   int
}

func (s *modeStat) median() float64 { return percentile(s.rtts, 0.5) }
func (s *modeStat) p95() float64    { return percentile(s.rtts, 0.95) }

func (s *modeStat) appMiB() float64 {
	if s.runs == 0 {
		return 0
	}
	return float64(s.appBytes) / float64(s.runs) / (1 << 20)
}

func (s *modeStat) wireMiB() float64 {
	if s.runs == 0 {
		return 0
	}
	return float64(s.wireBytes) / float64(s.runs) / (1 << 20)
}

func (s *modeStat) overhead() float64 {
	if s.appBytes <= 0 {
		return 0
	}
	return float64(s.wireBytes) / float64(s.appBytes)
}

func (s *modeStat) throughputKiB() float64 {
	if s.durationMs <= 0 {
		return 0
	}
	return float64(s.appBytes) / 1024 / (float64(s.durationMs) / 1000)
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64(nil), values...)
	sort.Float64s(cp)
	if p <= 0 {
		return cp[0]
	}
	if p >= 1 {
		return cp[len(cp)-1]
	}
	idx := int(math.Round(p * float64(len(cp)-1)))
	return cp[idx]
}

func aggregate(results []RunResult) map[string]map[Mode]*modeStat {
	out := make(map[string]map[Mode]*modeStat)
	for _, r := range results {
		byMode := out[r.Condition]
		if byMode == nil {
			byMode = make(map[Mode]*modeStat)
			out[r.Condition] = byMode
		}
		m := Mode(r.Mode)
		st := byMode[m]
		if st == nil {
			st = &modeStat{}
			byMode[m] = st
		}
		st.runs++
		st.missed += r.MissedPings
		st.appBytes += r.AppBytesSent + r.AppBytesRecv
		st.wireBytes += r.WireBytes
		st.durationMs += r.DurationMs
		st.rtts = append(st.rtts, r.RTTsMs...)
		if r.Error != "" {
			st.failures++
		}
	}
	return out
}

// writeReport writes the JSON summary, Markdown report, and SVG charts.
func writeReport(dir string, results []RunResult, opts RunOptions) error {
	stats := aggregate(results)
	var b strings.Builder
	fmt.Fprintf(&b, "# mc-gost synthetic network performance\n\n")
	fmt.Fprintf(&b, "Generated: %s\n\n", nowUTC())
	fmt.Fprintf(&b, "Commit: `%s` · %s\n\n", opts.Commit, opts.CommitTime)
	fmt.Fprintf(&b, "This compares a direct Minecraft-style TCP connection (`plain`) with the real mc-gost proxy and GOST KCP tunnel (`kcp`) under Linux `tc netem` conditions.\n\n")
	fmt.Fprintf(&b, "- Conditions: delay is split one-way across both veth directions; loss is split as half per direction; jitter is per direction.\n")
	fmt.Fprintf(&b, "- Workload: %s, keepalive-style application pings every %s, constant %.2f Mbps total (%.2f Mbps client→server, %.2f Mbps server→client).\n",
		opts.Workload.Duration, opts.Workload.PingInterval,
		mbps(opts.Workload.ClientBytesSec+opts.Workload.ServerBytesSec),
		mbps(opts.Workload.ClientBytesSec), mbps(opts.Workload.ServerBytesSec))
	modes := modesFor(opts)
	fmt.Fprintf(&b, "- Run settings: %d repetitions, parallel %d, TCP %s, loss %s, KCP `aes` `mode: fast`, FEC %d/%d, `nocomp: true`, MTU 1350, netem %s.\n",
		opts.Reps, opts.Parallel, strings.Join(opts.TCPCCs, "+"), lossLabel(opts), opts.FECData, opts.FECParity, netemState(opts.Netem))
	fmt.Fprintf(&b, "- `wire` is the sum of veth tx bytes, including TCP/UDP/IP, protections, retransmissions, and KCP overhead. `app` is framed payload bytes in both directions at the mock client. `overhead` is wire/app.\n")
	fmt.Fprintf(&b, "- TCP congestion control applies only to the `*-TCP` plain series; the KCP series is UDP and is unaffected by it.\n")
	if !opts.Netem {
		fmt.Fprintf(&b, "- **Smoke mode:** netem was disabled, so these numbers are functional validation, not WAN measurements.\n")
	}
	fmt.Fprintf(&b, "\n## Results\n\n")
	fmt.Fprintf(&b, "| Condition | Mode | RTT median | RTT p95 | missed | app MiB | wire MiB | overhead | app KiB/s | failures |\n")
	fmt.Fprintf(&b, "|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, c := range opts.Scenarios {
		for _, mode := range modes {
			st := stats[c.ID][mode]
			if st == nil {
				continue
			}
			fmt.Fprintf(&b, "| %s | %s | %.1f ms | %.1f ms | %d | %.2f | %.2f | %.2fx | %.1f | %d |\n",
				c.Title(), mode.Label(), st.median(), st.p95(), st.missed,
				st.appMiB(), st.wireMiB(), st.overhead(), st.throughputKiB(), st.failures)
		}
	}
	fmt.Fprintf(&b, "\n## RTT\n\n")
	fmt.Fprintf(&b, "![RTT median](rtt-median.svg)\n\n![RTT p95](rtt-p95.svg)\n\n")
	for _, c := range opts.Scenarios {
		fmt.Fprintf(&b, "### %s\n\n![%s RTT over time](rtt-%s.svg)\n\n", c.Title(), c.ID, strings.ToLower(c.ID))
	}
	fmt.Fprintf(&b, "## Traffic and throughput\n\n")
	fmt.Fprintf(&b, "![Wire traffic](traffic-wire.svg)\n\n![Wire overhead](traffic-overhead.svg)\n\n![Application throughput](throughput.svg)\n\n")
	fmt.Fprintf(&b, "## Caveats\n\n")
	fmt.Fprintf(&b, "- Synthetic traffic is not a real Minecraft client. RTT is an application keepalive-style round trip, not the client's displayed latency counter.\n")
	fmt.Fprintf(&b, "- Linux netem drops packets statistically and does not model every real WAN failure mode. Results are for comparison and regression detection, not absolute predictions.\n")
	fmt.Fprintf(&b, "- Host CPU, offload, qdisc, KCP FEC, and the exact server-side deployment affect absolute numbers. Run on an otherwise idle, dedicated Linux host.\n")
	fmt.Fprintf(&b, "- KCP uses the server-authoritative `mode: fast`, FEC %d/%d, AES, smux v1, MTU 1350; plain uses the same workload over TCP.\n", opts.FECData, opts.FECParity)

	reportPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(reportPath, []byte(b.String()), 0o644); err != nil {
		return err
	}
	// A compact summary is convenient for CI job summaries and chat output.
	summary := summaryMarkdown(opts, stats)
	if err := os.WriteFile(filepath.Join(dir, "summary.md"), []byte(summary), 0o644); err != nil {
		return err
	}
	if stepSummary := os.Getenv("GITHUB_STEP_SUMMARY"); stepSummary != "" {
		f, err := os.OpenFile(stepSummary, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString(summary)
			_ = f.Close()
		}
	}

	// Bar charts. Category labels are split over two lines so the six
	// conditions never collide horizontally.
	meta := chartMetadata(opts)
	var cats, names, subs []string
	for _, c := range opts.Scenarios {
		cats = append(cats, c.ID)
		names = append(names, c.Label)
		subs = append(subs, fmt.Sprintf("%.3g%% / %dms / %dms", c.LossPct, c.RTTMs, c.JitterMs))
	}

	if err := writeGroupedBars(filepath.Join(dir, "rtt-median.svg"),
		"Median application RTT", "Cubic vs BBR vs GOST KCP", cats, names, subs, meta, "ms",
		seriesFor(opts.Scenarios, stats, modes, func(s *modeStat) float64 { return s.median() })...); err != nil {
		return err
	}
	if err := writeGroupedBars(filepath.Join(dir, "rtt-p95.svg"),
		"p95 application RTT", "Cubic vs BBR vs GOST KCP", cats, names, subs, meta, "ms",
		seriesFor(opts.Scenarios, stats, modes, func(s *modeStat) float64 { return s.p95() })...); err != nil {
		return err
	}
	if err := writeGroupedBars(filepath.Join(dir, "traffic-wire.svg"),
		"WAN wire traffic per run", "Sum of both veth directions", cats, names, subs, meta, "MiB",
		seriesFor(opts.Scenarios, stats, modes, func(s *modeStat) float64 { return s.wireMiB() })...); err != nil {
		return err
	}
	if err := writeGroupedBars(filepath.Join(dir, "traffic-overhead.svg"),
		"Wire bytes per application byte", "Lower is better", cats, names, subs, meta, "x",
		seriesFor(opts.Scenarios, stats, modes, func(s *modeStat) float64 { return s.overhead() })...); err != nil {
		return err
	}
	if err := writeGroupedBars(filepath.Join(dir, "throughput.svg"),
		"Application throughput", "Bidirectional framed payload", cats, names, subs, meta, "KiB/s",
		seriesFor(opts.Scenarios, stats, modes, func(s *modeStat) float64 { return s.throughputKiB() })...); err != nil {
		return err
	}

	// RTT time series per condition.
	for _, c := range opts.Scenarios {
		var series []chartSeries
		for _, mode := range modes {
			st := stats[c.ID][mode]
			if st != nil {
				series = append(series, chartSeries{mode.Label(), colorFor(mode), st.rtts})
			}
		}
		if len(series) == 0 {
			continue
		}
		if err := writeLines(filepath.Join(dir, "rtt-"+strings.ToLower(c.ID)+".svg"),
			fmt.Sprintf("%s · %s — application RTT", c.ID, c.Label),
			fmt.Sprintf("%.3g%% loss / %dms RTT / %dms jitter", c.LossPct, c.RTTMs, c.JitterMs),
			meta,
			series...); err != nil {
			return err
		}
	}
	return nil
}

func summaryMarkdown(opts RunOptions, stats map[string]map[Mode]*modeStat) string {
	var b strings.Builder
	modes := modesFor(opts)
	fmt.Fprintf(&b, "## mc-gost synthetic performance\n\n")
	fmt.Fprintf(&b, "`%s` · %s · %.2f Mbps total (%.2f up / %.2f down) · %s · %d reps · parallel %d · loss %s · TCP %s\n\n",
		opts.Commit, opts.CommitTime,
		mbps(opts.Workload.ClientBytesSec+opts.Workload.ServerBytesSec),
		mbps(opts.Workload.ClientBytesSec), mbps(opts.Workload.ServerBytesSec),
		opts.Workload.Duration, opts.Reps, opts.Parallel, lossLabel(opts), strings.Join(opts.TCPCCs, "+"))
	fmt.Fprintf(&b, "| Condition | Mode | median / p95 | wire | overhead |\n")
	fmt.Fprintf(&b, "|---|---|---:|---:|---:|\n")
	for _, c := range opts.Scenarios {
		for _, mode := range modes {
			st := stats[c.ID][mode]
			if st == nil {
				continue
			}
			fmt.Fprintf(&b, "| %s | %s | %.1f / %.1f ms | %.2f MiB | %.2fx |\n",
				c.Title(), mode.Label(), st.median(), st.p95(), st.wireMiB(), st.overhead())
		}
	}
	fmt.Fprintf(&b, "\nArtifacts: `report.md`, `data.json`, `rtt-*.svg`, `traffic-*.svg`, `throughput.svg`.\n")
	return b.String()
}

func seriesFor(conds []Condition, stats map[string]map[Mode]*modeStat, modes []Mode, f func(*modeStat) float64) []chartSeries {
	out := make([]chartSeries, 0, len(modes))
	for _, mode := range modes {
		vals := make([]float64, 0, len(conds))
		for _, c := range conds {
			st := stats[c.ID][mode]
			if st == nil {
				vals = append(vals, 0)
				continue
			}
			vals = append(vals, f(st))
		}
		out = append(out, chartSeries{mode.Label(), colorFor(mode), vals})
	}
	return out
}

func colorFor(mode Mode) string {
	switch mode {
	case ModeKCP:
		return "#34d399"
	case PlainMode("cubic"):
		return "#60a5fa"
	case PlainMode("bbr"):
		return "#f59e0b"
	default:
		return "#a78bfa"
	}
}

func lossLabel(opts RunOptions) string {
	if opts.LossModel == "bursty" {
		return fmt.Sprintf("bursty corr=%d%%", opts.LossCorrelation)
	}
	return "random"
}

func nowUTC() string { return time.Now().UTC().Format("2006-01-02 15:04:05 UTC") }

type chartSeries struct {
	name   string
	color  string
	values []float64
}

type chartMeta struct {
	commit string
	run    string
}

func chartMetadata(opts RunOptions) chartMeta {
	netem := "off"
	if opts.Netem {
		netem = "on"
	}
	settings := fmt.Sprintf(
		"%.2f Mbps (%.2f/%.2f) · %s · %d reps · par %d · TCP %s · loss %s · KCP AES fast FEC %d/%d nocomp MTU 1350 · netem %s",
		mbps(opts.Workload.ClientBytesSec+opts.Workload.ServerBytesSec),
		mbps(opts.Workload.ClientBytesSec), mbps(opts.Workload.ServerBytesSec),
		opts.Workload.Duration, opts.Reps, opts.Parallel,
		strings.Join(opts.TCPCCs, "+"), lossLabel(opts),
		opts.FECData, opts.FECParity, netem,
	)
	return chartMeta{
		commit: fmt.Sprintf("commit %s · %s", opts.Commit, opts.CommitTime),
		run:    settings,
	}
}

func mbps(bytesPerSecond int) float64 {
	return float64(bytesPerSecond) * 8 / 1_000_000
}

// barValue keeps bar-top labels short enough to fit above narrow grouped bars.
// Axis units are shown in the y-axis title and the report table has full values.
func barValue(v float64, unit string) string {
	if v == 0 {
		return "0"
	}
	switch unit {
	case "ms":
		if v >= 100 {
			return fmt.Sprintf("%.0f", v)
		}
		if v >= 10 {
			return fmt.Sprintf("%.1f", v)
		}
		return fmt.Sprintf("%.2f", v)
	case "MiB":
		if v >= 10 {
			return fmt.Sprintf("%.1f", v)
		}
		return fmt.Sprintf("%.2f", v)
	case "x":
		return fmt.Sprintf("%.2f", v)
	case "KiB/s":
		if v >= 100 {
			return fmt.Sprintf("%.0f", v)
		}
		return fmt.Sprintf("%.1f", v)
	default:
		return fmt.Sprintf("%.1f", v)
	}
}

func netemState(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

const (
	svgW = 1000
	svgH = 500
	mL   = 78
	mR   = 28
	mT   = 108
	mB   = 142
)

func writeGroupedBars(path, title, subtitle string, cats, names, subs []string, meta chartMeta, unit string, series ...chartSeries) error {
	var maxV float64
	for _, s := range series {
		for _, v := range s.values {
			if v > maxV {
				maxV = v
			}
		}
	}
	if maxV <= 0 {
		maxV = 1
	}
	maxV *= 1.15
	plotW := svgW - mL - mR
	plotH := svgH - mT - mB
	var b strings.Builder
	startSVG(&b, title, subtitle, meta)
	axes(&b, maxV, unit)
	n := len(cats)
	if n == 0 {
		return writeSVG(path, b.String())
	}
	groupW := float64(plotW) / float64(n)
	if len(series) == 0 {
		return writeSVG(path, b.String())
	}
	gap := groupW * 0.03
	barW := (groupW*0.78 - gap*float64(len(series)-1)) / float64(len(series))
	if barW < 2 {
		barW = 2
	}
	totalW := float64(len(series))*barW + float64(len(series)-1)*gap
	for i, cat := range cats {
		x0 := float64(mL) + float64(i)*groupW
		for j, s := range series {
			if i >= len(s.values) {
				continue
			}
			v := s.values[i]
			h := v / maxV * float64(plotH)
			x := x0 + (groupW-totalW)/2 + float64(j)*(barW+gap)
			y := float64(mT+plotH) - h
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" rx="2"/>`+"\n", x, y, barW, h, s.color)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="9" text-anchor="middle" fill="#e5e7eb">%s</text>`+"\n",
				x+barW/2, y-4, html.EscapeString(barValue(v, unit)))
		}
		label := cat
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="13" font-weight="600" text-anchor="middle" fill="#cbd5e1">%s</text>`+"\n",
			x0+groupW/2, float64(mT+plotH+22), html.EscapeString(label))
		nameLines := []string(nil)
		if i < len(names) {
			maxChars := int(groupW / 6.5)
			if maxChars < 10 {
				maxChars = 10
			}
			nameLines = wrapLabel(names[i], maxChars)
		}
		for j, line := range nameLines {
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="11" text-anchor="middle" fill="#cbd5e1">%s</text>`+"\n",
				x0+groupW/2, float64(mT+plotH+39+j*14), html.EscapeString(line))
		}
		if i < len(subs) {
			y := mT + plotH + 39 + len(nameLines)*14
			fmt.Fprintf(&b, `<text x="%.1f" y="%d" font-size="10" text-anchor="middle" fill="#8b93a1">%s</text>`+"\n",
				x0+groupW/2, y, html.EscapeString(subs[i]))
		}
	}
	legend(&b, series)
	endSVG(&b)
	return writeSVG(path, b.String())
}

func writeLines(path, title, subtitle string, meta chartMeta, series ...chartSeries) error {
	maxX, maxY := 0, 1.0
	for _, s := range series {
		if len(s.values) > maxX {
			maxX = len(s.values)
		}
		for _, v := range s.values {
			if v > maxY {
				maxY = v
			}
		}
	}
	maxY *= 1.15
	plotW := svgW - mL - mR
	plotH := svgH - mT - mB
	var b strings.Builder
	startSVG(&b, title, subtitle, meta)
	axes(&b, maxY, "ms")
	if maxX == 0 {
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="16" text-anchor="middle" fill="#9ca3af">no successful RTT samples</text>`+"\n",
			float64(svgW)/2, float64(mT+plotH/2))
	} else {
		for _, s := range series {
			if len(s.values) < 2 {
				continue
			}
			var pts []string
			for i, v := range s.values {
				x := float64(mL) + float64(i)/float64(maxInt(1, maxX-1))*float64(plotW)
				y := float64(mT+plotH) - v/maxY*float64(plotH)
				pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, y))
			}
			fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="2" points="%s"/>`+"\n", s.color, strings.Join(pts, " "))
		}
		for i := 0; i <= 4; i++ {
			x := float64(mL) + float64(i)/4*float64(plotW)
			label := int(math.Round(float64(i) / 4 * float64(maxX-1)))
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="11" text-anchor="middle" fill="#9ca3af">%d</text>`+"\n",
				x, float64(mT+plotH+20), label)
		}
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="12" text-anchor="middle" fill="#6b7280">ping sample</text>`+"\n",
			float64(mL+plotW/2), float64(mT+plotH+38))
	}
	legend(&b, series)
	endSVG(&b)
	return writeSVG(path, b.String())
}

func startSVG(b *strings.Builder, title, subtitle string, meta chartMeta) {
	fmt.Fprintf(b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" font-family="ui-sans-serif, system-ui, -apple-system, Segoe UI, sans-serif">`+"\n",
		svgW, svgH, svgW, svgH)
	fmt.Fprintf(b, `<rect width="100%%" height="100%%" fill="#111318"/>`+"\n")
	fmt.Fprintf(b, `<text x="%d" y="32" font-size="20" font-weight="600" fill="#f3f4f6">%s</text>`+"\n", mL, html.EscapeString(title))
	fmt.Fprintf(b, `<text x="%d" y="54" font-size="12" fill="#9ca3af">%s</text>`+"\n", mL, html.EscapeString(subtitle))
	fmt.Fprintf(b, `<text x="%d" y="%d" font-size="11" fill="#9ca3af">%s</text>`+"\n", mL, svgH-28, html.EscapeString(meta.commit))
	fmt.Fprintf(b, `<text x="%d" y="%d" font-size="11" fill="#6b7280">%s</text>`+"\n", mL, svgH-10, html.EscapeString(meta.run))
}

func endSVG(b *strings.Builder) {
	b.WriteString("</svg>\n")
}

func axes(b *strings.Builder, maxV float64, unit string) {
	plotW := svgW - mL - mR
	plotH := svgH - mT - mB
	fmt.Fprintf(b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#374151"/>`+"\n",
		mL, mT, mL, mT+plotH)
	fmt.Fprintf(b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#374151"/>`+"\n",
		mL, mT+plotH, mL+plotW, mT+plotH)
	for i := 0; i <= 5; i++ {
		v := maxV * float64(i) / 5
		y := float64(mT+plotH) - v/maxV*float64(plotH)
		fmt.Fprintf(b, `<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" stroke="#252a33"/>`+"\n",
			mL, y, mL+plotW, y)
		fmt.Fprintf(b, `<text x="%d" y="%.1f" font-size="11" text-anchor="end" fill="#9ca3af">%.1f</text>`+"\n",
			mL-8, y+4, v)
	}
	fmt.Fprintf(b, `<text x="18" y="%d" font-size="11" fill="#6b7280" transform="rotate(-90 18 %d)">%s</text>`+"\n",
		mT+plotH/2, mT+plotH/2, html.EscapeString(unit))
}

func legend(b *strings.Builder, series []chartSeries) {
	x := float64(mL)
	for _, s := range series {
		fmt.Fprintf(b, `<rect x="%.1f" y="74" width="12" height="12" rx="2" fill="%s"/>`+"\n", x, s.color)
		fmt.Fprintf(b, `<text x="%.1f" y="85" font-size="12" fill="#d1d5db">%s</text>`+"\n", x+18, html.EscapeString(s.name))
		x += 90
	}
}

func writeSVG(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o644)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// wrapLabel wraps a short scenario label into at most three lines. Longer
// labels are truncated with an ellipsis so adjacent chart categories cannot
// overlap.
func wrapLabel(s string, max int) []string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return nil
	}
	var lines []string
	cur := ""
	for _, f := range fields {
		if len([]rune(f)) > max {
			f = string([]rune(f)[:max-1]) + "…"
		}
		if cur == "" {
			cur = f
			continue
		}
		if len([]rune(cur))+1+len([]rune(f)) <= max {
			cur += " " + f
			continue
		}
		lines = append(lines, cur)
		cur = f
		if len(lines) == 3 {
			break
		}
	}
	if len(lines) < 3 && cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) == 3 && cur != "" && lines[2] != cur {
		lines[2] += "…"
	}
	return lines
}
