package perf

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	serverIP     = "10.255.240.2"
	clientIP     = "10.255.240.1"
	kcpListen    = 18443
	plainPort    = 25565
	upstreamPort = 25566
	readyTimeout = 10 * time.Second
)

// RunOptions controls the orchestrator.
type RunOptions struct {
	OutDir          string
	Reps            int
	Parallel        int
	Netem           bool
	Scenarios       []Condition
	Workload        Workload
	Key             string
	FECData         int
	FECParity       int
	Commit          string
	CommitTime      string
	TCPCCs          []string
	LossModel       string
	LossCorrelation int
}

func normalizeTCPCCs(in []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, raw := range in {
		for _, part := range strings.Split(raw, ",") {
			cc := strings.ToLower(strings.TrimSpace(part))
			if cc == "" || seen[cc] {
				continue
			}
			seen[cc] = true
			out = append(out, cc)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), DefaultTCPCCs...)
	}
	return out
}

func modesFor(opts RunOptions) []Mode {
	modes := make([]Mode, 0, len(opts.TCPCCs)+1)
	for _, cc := range opts.TCPCCs {
		modes = append(modes, PlainMode(cc))
	}
	return append(modes, ModeKCP)
}

// Run executes the plain and KCP workloads for every condition and writes the
// report, JSON data, and SVG charts. Conditions run in parallel, one isolated
// namespace pair per worker.
func Run(ctx context.Context, opts RunOptions) error {
	if opts.OutDir == "" {
		opts.OutDir = "perf-results"
	}
	if opts.Reps <= 0 {
		opts.Reps = 3
	}
	if opts.Workload.Duration <= 0 {
		opts.Workload = DefaultWorkload()
	}
	if err := opts.Workload.Validate(); err != nil {
		return err
	}
	if len(opts.Scenarios) == 0 {
		opts.Scenarios = Conditions
	}
	if opts.Key == "" {
		opts.Key = defaultKey
	}
	if opts.FECData == 0 && opts.FECParity == 0 {
		opts.FECData, opts.FECParity = 10, 3
	}
	if opts.Commit == "" || opts.CommitTime == "" {
		commit, when := gitMetadata()
		if opts.Commit == "" {
			opts.Commit = commit
		}
		if opts.CommitTime == "" {
			opts.CommitTime = when
		}
	}
	if opts.Commit == "" {
		opts.Commit = "unknown"
	}
	opts.CommitTime = formatCommitTime(opts.CommitTime)
	if len(opts.TCPCCs) == 0 {
		opts.TCPCCs = append([]string(nil), DefaultTCPCCs...)
	}
	opts.TCPCCs = normalizeTCPCCs(opts.TCPCCs)
	for _, cc := range opts.TCPCCs {
		if err := validateTCPCC(cc); err != nil {
			return err
		}
	}
	opts.LossModel = strings.ToLower(strings.TrimSpace(opts.LossModel))
	if opts.LossModel == "" {
		opts.LossModel = "random"
	}
	if opts.LossModel != "random" && opts.LossModel != "bursty" {
		return fmt.Errorf("loss model must be random or bursty, got %q", opts.LossModel)
	}
	if opts.LossCorrelation <= 0 {
		opts.LossCorrelation = 75
	}
	if opts.LossCorrelation > 100 {
		return fmt.Errorf("loss correlation must be 0-100, got %d", opts.LossCorrelation)
	}
	if opts.Parallel <= 0 {
		opts.Parallel = len(opts.Scenarios)
	}
	if !opts.Netem {
		opts.Parallel = 1
	}
	if opts.Parallel > len(opts.Scenarios) {
		opts.Parallel = len(opts.Scenarios)
	}
	if opts.Parallel < 1 {
		opts.Parallel = 1
	}
	if err := os.MkdirAll(filepath.Join(opts.OutDir, "logs"), 0o755); err != nil {
		return err
	}

	envs := make([]*netEnv, 0, opts.Parallel)
	for i := 0; i < opts.Parallel; i++ {
		env, err := setupEnv(ctx, opts, i)
		if err != nil {
			for _, e := range envs {
				e.close()
			}
			return err
		}
		envs = append(envs, env)
	}
	defer func() {
		for _, e := range envs {
			e.close()
		}
	}()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	modes := modesFor(opts)
	jobs := make(chan Condition)
	var mu sync.Mutex
	var results []RunResult
	var workerErr error
	var wg sync.WaitGroup
	for _, env := range envs {
		wg.Add(1)
		go func(env *netEnv) {
			defer wg.Done()
			for c := range jobs {
				if runCtx.Err() != nil {
					return
				}
				if err := env.apply(c); err != nil {
					mu.Lock()
					if workerErr == nil {
						workerErr = err
					}
					mu.Unlock()
					cancel()
					return
				}
				for rep := 1; rep <= opts.Reps; rep++ {
					for _, mode := range modes {
						if runCtx.Err() != nil {
							return
						}
						res := runOne(runCtx, env, opts, c, mode, rep)
						mu.Lock()
						results = append(results, res)
						if err := writeResults(opts.OutDir, results); err != nil && workerErr == nil {
							workerErr = err
							cancel()
						}
						fmt.Printf("%s %-5s rep=%d rtts=%d missed=%d wire=%d err=%q\n",
							c.ID, mode, rep, len(res.RTTsMs), res.MissedPings, res.WireBytes, res.Error)
						mu.Unlock()
					}
				}
			}
		}(env)
	}
sendLoop:
	for _, c := range opts.Scenarios {
		select {
		case jobs <- c:
		case <-runCtx.Done():
			break sendLoop
		}
	}
	close(jobs)
	wg.Wait()
	if workerErr != nil {
		return workerErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	order := make(map[string]int, len(opts.Scenarios))
	for i, c := range opts.Scenarios {
		order[c.ID] = i
	}
	modeOrder := make(map[string]int, len(modes))
	for i, m := range modes {
		modeOrder[string(m)] = i
	}
	sort.Slice(results, func(i, j int) bool {
		if order[results[i].Condition] != order[results[j].Condition] {
			return order[results[i].Condition] < order[results[j].Condition]
		}
		if results[i].Repetition != results[j].Repetition {
			return results[i].Repetition < results[j].Repetition
		}
		return modeOrder[results[i].Mode] < modeOrder[results[j].Mode]
	})

	if err := writeResults(opts.OutDir, results); err != nil {
		return err
	}
	if err := writeReport(opts.OutDir, results, opts); err != nil {
		return err
	}
	failures := 0
	for _, r := range results {
		if r.Error != "" {
			failures++
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d of %d runs failed; see %s", failures, len(results), opts.OutDir)
	}
	return nil
}

func runOne(ctx context.Context, env *netEnv, opts RunOptions, c Condition, mode Mode, rep int) RunResult {
	res := RunResult{
		ClientResult: ClientResult{
			Condition:  c.ID,
			Mode:       string(mode),
			Repetition: rep,
		},
	}
	prefix := fmt.Sprintf("%s-%s-r%d", c.ID, mode, rep)
	logPath := filepath.Join(opts.OutDir, "logs", prefix+".log")
	resultPath := filepath.Join(opts.OutDir, "logs", prefix+".json")
	readyServer := filepath.Join(opts.OutDir, "logs", prefix+"-server.ready")
	readyGost := filepath.Join(opts.OutDir, "logs", prefix+"-gost.ready")
	readyProxy := filepath.Join(opts.OutDir, "logs", prefix+"-proxy.ready")
	_ = os.Remove(resultPath)

	serverListen := netJoin(env.serverAddr(), plainPort)
	clientAddr := netJoin(env.serverAddr(), plainPort)
	if mode == ModeKCP {
		serverListen = netJoin("127.0.0.1", upstreamPort)
		clientAddr = netJoin("127.0.0.1", plainPort)
	}
	serverArgs := []string{
		"-listen", serverListen,
		"-ready", readyServer,
		"-proxy-v2=" + strconv.FormatBool(mode == ModeKCP),
		"-duration", opts.Workload.Duration.String(),
	}
	clientArgs := []string{
		"-addr", clientAddr,
		"-out", resultPath,
		"-condition", c.ID,
		"-mode", string(mode),
		"-rep", strconv.Itoa(rep),
		"-duration", opts.Workload.Duration.String(),
	}
	if mode != ModeKCP {
		serverArgs = append(serverArgs, "-tcp-cc", mode.TCPCC())
		clientArgs = append(clientArgs, "-tcp-cc", mode.TCPCC())
	}

	var children []*child
	defer func() {
		for i := len(children) - 1; i >= 0; i-- {
			children[i].stop()
		}
	}()

	server, err := startChild(ctx, env, env.nsB, "server", serverArgs, logPath, readyServer)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	children = append(children, server)

	if mode == ModeKCP {
		gost, err := startChild(ctx, env, env.nsB, "gost",
			[]string{
				"-listen", netJoin(env.serverAddr(), kcpListen),
				"-upstream", netJoin("127.0.0.1", upstreamPort),
				"-ready", readyGost,
				"-key", opts.Key,
				"-fec-data", strconv.Itoa(opts.FECData),
				"-fec-parity", strconv.Itoa(opts.FECParity),
			}, logPath, readyGost)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		children = append(children, gost)

		proxyChild, err := startChild(ctx, env, env.nsA, "proxy",
			[]string{
				"-listen", netJoin("127.0.0.1", plainPort),
				"-tunnel", netJoin(env.serverAddr(), kcpListen),
				"-ready", readyProxy,
				"-key", opts.Key,
				"-fec-data", strconv.Itoa(opts.FECData),
				"-fec-parity", strconv.Itoa(opts.FECParity),
			}, logPath, readyProxy)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		children = append(children, proxyChild)
	}

	before, err := env.wire()
	if err != nil {
		res.Error = err.Error()
		return res
	}

	clientCtx, cancel := context.WithTimeout(ctx, opts.Workload.Duration+30*time.Second)
	defer cancel()
	clientLog := filepath.Join(opts.OutDir, "logs", prefix+"-client.log")
	_ = os.Remove(clientLog)
	client := env.command(clientCtx, env.nsA, "client", clientArgs...)
	client.Stdout = mustLog(clientLog)
	client.Stderr = client.Stdout
	err = client.Run()
	if f, ok := client.Stdout.(*os.File); ok && f != os.Stdout && f != os.Stderr {
		_ = f.Close()
	}
	if err != nil {
		res.Error = fmt.Sprintf("client: %v", err)
	}
	if body, err := os.ReadFile(resultPath); err == nil {
		var cr ClientResult
		if err := json.Unmarshal(body, &cr); err == nil {
			res.ClientResult = cr
		} else {
			res.Error = fmt.Sprintf("client result: %v", err)
		}
	} else if res.Error == "" {
		res.Error = fmt.Sprintf("client result missing: %v", err)
	}
	after, err := env.wire()
	if err != nil && res.Error == "" {
		res.Error = err.Error()
	}
	if after >= before {
		res.WireBytes = after - before
	}
	return res
}

func writeResults(dir string, results []RunResult) error {
	body, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "data.json"), append(body, '\n'), 0o644)
}

func netJoin(host string, port int) string {
	return host + ":" + strconv.Itoa(port)
}

type child struct {
	cmd      *exec.Cmd
	log      *os.File
	stopOnce sync.Once
}

func startChild(ctx context.Context, env *netEnv, ns, role string, args []string, logPath, readyPath string) (*child, error) {
	_ = os.Remove(readyPath)
	cmd := env.command(ctx, ns, role, args...)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	cmd.Stdout = f
	cmd.Stderr = f
	if err := cmd.Start(); err != nil {
		f.Close()
		return nil, err
	}
	if err := waitReady(readyPath, readyTimeout); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		f.Close()
		return nil, fmt.Errorf("%s not ready: %w (log %s)", role, err, logPath)
	}
	return &child{cmd: cmd, log: f}, nil
}

func waitReady(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", filepath.Base(path))
}

func (c *child) stop() {
	if c == nil || c.cmd == nil {
		return
	}
	c.stopOnce.Do(func() {
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Signal(os.Interrupt)
		}
		done := make(chan struct{})
		go func() {
			_ = c.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			<-done
		}
		if c.log != nil {
			_ = c.log.Close()
		}
	})
}

func mustLog(path string) *os.File {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return os.Stdout
	}
	return f
}

// netEnv is the testbed topology. With netem enabled it owns two network
// namespaces connected by a veth pair. Without it, everything runs on loopback
// for a local functional smoke test.
type netEnv struct {
	netem     bool
	nsA, nsB  string
	vethA     string
	vethB     string
	ipA, ipB  string
	exePath   string
	lossModel string
	lossCorr  int
}

func setupEnv(ctx context.Context, opts RunOptions, id int) (*netEnv, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	suffix := strconv.Itoa(id)
	e := &netEnv{
		netem:     opts.Netem,
		nsA:       "mcgost-pa-" + suffix,
		nsB:       "mcgost-pb-" + suffix,
		vethA:     "mgva" + suffix,
		vethB:     "mgvb" + suffix,
		ipA:       clientIP,
		ipB:       serverIP,
		exePath:   exe,
		lossModel: opts.LossModel,
		lossCorr:  opts.LossCorrelation,
	}
	if !opts.Netem {
		e.nsA, e.nsB = "", ""
		return e, nil
	}
	if os.Geteuid() != 0 {
		return nil, fmt.Errorf("netem mode needs root (run with sudo) or use -netem=false")
	}
	if _, err := exec.LookPath("ip"); err != nil {
		return nil, err
	}
	if _, err := exec.LookPath("tc"); err != nil {
		return nil, err
	}
	if _, err := exec.LookPath("nsenter"); err != nil {
		return nil, err
	}
	// Remove stale namespaces from a previous interrupted run. Errors mean
	// they were not present.
	_ = e.exec(ctx, "ip", "netns", "del", e.nsA)
	_ = e.exec(ctx, "ip", "netns", "del", e.nsB)
	if err := e.exec(ctx, "ip", "netns", "add", e.nsA); err != nil {
		return nil, err
	}
	if err := e.exec(ctx, "ip", "netns", "add", e.nsB); err != nil {
		e.close()
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			e.close()
		}
	}()
	if err := e.exec(ctx, "ip", "link", "add", e.vethA, "type", "veth", "peer", "name", e.vethB); err != nil {
		return nil, err
	}
	for _, step := range [][]string{
		{"link", "set", e.vethA, "netns", e.nsA},
		{"link", "set", e.vethB, "netns", e.nsB},
	} {
		if err := e.exec(ctx, "ip", step...); err != nil {
			return nil, err
		}
	}
	for _, side := range []struct {
		ns, dev, ip string
	}{{e.nsA, e.vethA, e.ipA}, {e.nsB, e.vethB, e.ipB}} {
		if err := e.nsExec(ctx, side.ns, "ip", "addr", "add", side.ip+"/24", "dev", side.dev); err != nil {
			return nil, err
		}
		if err := e.nsExec(ctx, side.ns, "ip", "link", "set", side.dev, "up"); err != nil {
			return nil, err
		}
		if err := e.nsExec(ctx, side.ns, "ip", "link", "set", "lo", "up"); err != nil {
			return nil, err
		}
	}
	cleanup = false
	return e, nil
}

func (e *netEnv) serverAddr() string {
	if e.netem {
		return e.ipB
	}
	return "127.0.0.1"
}

func (e *netEnv) command(ctx context.Context, ns, role string, args ...string) *exec.Cmd {
	if e.netem {
		full := append([]string{"--net=" + nsFile(ns), e.exePath, role}, args...)
		return exec.CommandContext(ctx, "nsenter", full...)
	}
	return exec.CommandContext(ctx, e.exePath, append([]string{role}, args...)...)
}

func (e *netEnv) exec(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (e *netEnv) nsExec(ctx context.Context, ns string, name string, args ...string) error {
	full := append([]string{"--net=" + nsFile(ns), name}, args...)
	return e.exec(ctx, "nsenter", full...)
}

func nsFile(ns string) string {
	return "/var/run/netns/" + ns
}

func (e *netEnv) apply(c Condition) error {
	if !e.netem {
		return nil
	}
	ctx := context.Background()
	for _, side := range []struct {
		ns, dev string
	}{{e.nsA, e.vethA}, {e.nsB, e.vethB}} {
		_ = e.nsExec(ctx, side.ns, "tc", "qdisc", "del", "dev", side.dev, "root")
		delay := c.RTTMs / 2
		loss := c.LossPct / 2
		if delay == 0 && loss == 0 {
			continue
		}
		args := []string{"qdisc", "replace", "dev", side.dev, "root", "netem", "limit", "100000"}
		if delay > 0 {
			args = append(args, "delay", fmt.Sprintf("%dms", delay))
			if c.JitterMs > 0 {
				args = append(args, fmt.Sprintf("%dms", c.JitterMs), "distribution", "normal")
			}
		}
		if loss > 0 {
			if e.lossModel == "bursty" {
				args = append(args, "loss", "random", fmt.Sprintf("%.4f%%", loss), fmt.Sprintf("%d%%", e.lossCorr))
			} else {
				args = append(args, "loss", fmt.Sprintf("%.4f%%", loss))
			}
		}
		if err := e.nsExec(ctx, side.ns, "tc", args...); err != nil {
			return err
		}
	}
	return nil
}

func (e *netEnv) wire() (int64, error) {
	if !e.netem {
		return 0, nil
	}
	var total int64
	for _, side := range []struct {
		ns, dev string
	}{{e.nsA, e.vethA}, {e.nsB, e.vethB}} {
		out, err := exec.Command("nsenter", "--net="+nsFile(side.ns), "ip", "-s", "-j", "link", "show", "dev", side.dev).Output()
		if err != nil {
			return 0, err
		}
		var links []struct {
			Stats64 struct {
				TX struct {
					Bytes int64 `json:"bytes"`
				} `json:"tx"`
			} `json:"stats64"`
		}
		if err := json.Unmarshal(out, &links); err != nil {
			return 0, err
		}
		if len(links) == 0 {
			return 0, fmt.Errorf("no link stats for %s", side.dev)
		}
		total += links[0].Stats64.TX.Bytes
	}
	return total, nil
}

func (e *netEnv) close() {
	if !e.netem {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = e.exec(ctx, "ip", "netns", "del", e.nsA)
	_ = e.exec(ctx, "ip", "netns", "del", e.nsB)
}
