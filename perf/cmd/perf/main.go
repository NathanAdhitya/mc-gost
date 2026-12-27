// Command mc-gost-perf runs the self-hosted Linux network performance harness.
// It needs root, iproute2, and tc/netem for real measurements; use
// -netem=false for a local functional smoke test.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mc-gost/perf"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = runOrchestrator(ctx, os.Args[2:])
	case "client":
		err = runClient(ctx, os.Args[2:])
	case "server":
		err = runServer(ctx, os.Args[2:])
	case "gost":
		err = runGost(ctx, os.Args[2:])
	case "proxy":
		err = runProxy(ctx, os.Args[2:])
	case "conditions":
		for _, c := range perf.Conditions {
			fmt.Printf("%s  %-20s loss=%.3g%% rtt=%dms jitter=%dms\n", c.ID, c.Label, c.LossPct, c.RTTMs, c.JitterMs)
		}
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "mc-gost-perf: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: mc-gost-perf <run|conditions|client|server|gost|proxy> [flags]")
}

func runOrchestrator(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	out := fs.String("out", "perf-results", "output directory")
	reps := fs.Int("reps", 3, "repetitions per condition/mode")
	netem := fs.Bool("netem", true, "use network namespaces and tc netem (needs root)")
	scenarios := fs.String("scenarios", "all", "comma-separated condition IDs or all")
	duration := fs.Duration("duration", 10*time.Second, "workload duration per run")
	key := fs.String("key", "", "KCP key (default built-in perf key)")
	fecData := fs.Int("fec-data", 10, "KCP data shards")
	fecParity := fs.Int("fec-parity", 3, "KCP parity shards")
	parallel := fs.Int("parallel", 0, "parallel scenario workers (0 = all scenarios, 1 = serial)")
	commit := fs.String("commit", os.Getenv("PERF_COMMIT"), "short commit hash shown in the report")
	commitTime := fs.String("commit-time", os.Getenv("PERF_COMMIT_TIME"), "commit datetime shown in the report")
	tcpCCs := fs.String("tcp-cc", envOr("PERF_TCP_CC", "cubic,bbr"), "comma-separated TCP congestion controls for plain mode")
	lossModel := fs.String("loss-model", envOr("PERF_LOSS_MODEL", "bursty"), "loss model: bursty or random")
	lossCorrelation := fs.Int("loss-correlation", envInt("PERF_LOSS_CORRELATION", 75), "netem loss correlation for bursty loss, 0-100")
	if err := fs.Parse(args); err != nil {
		return err
	}
	conds, err := perf.ParseScenarioList(*scenarios)
	if err != nil {
		return err
	}
	w := perf.DefaultWorkload()
	w.Duration = *duration
	return perf.Run(ctx, perf.RunOptions{
		OutDir:          *out,
		Reps:            *reps,
		Parallel:        *parallel,
		Netem:           *netem,
		Scenarios:       conds,
		Workload:        w,
		Key:             *key,
		FECData:         *fecData,
		FECParity:       *fecParity,
		Commit:          *commit,
		CommitTime:      *commitTime,
		TCPCCs:          []string{*tcpCCs},
		LossModel:       *lossModel,
		LossCorrelation: *lossCorrelation,
	})
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func runClient(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("client", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:25565", "server or proxy address")
	out := fs.String("out", "", "result JSON path")
	condition := fs.String("condition", "", "condition ID")
	mode := fs.String("mode", "plain", "plain or kcp")
	rep := fs.Int("rep", 0, "repetition")
	duration := fs.Duration("duration", 10*time.Second, "workload duration")
	tcpCC := fs.String("tcp-cc", "", "Linux TCP congestion control for the plain path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w := perf.DefaultWorkload()
	w.Duration = *duration
	res, err := perf.RunClient(ctx, perf.ClientOptions{
		Addr:       *addr,
		Out:        *out,
		Condition:  *condition,
		Mode:       *mode,
		Repetition: *rep,
		TCPCC:      *tcpCC,
		Workload:   w,
	})
	if err != nil {
		return err
	}
	if res.Error != "" {
		return fmt.Errorf("%s", res.Error)
	}
	return nil
}

func runServer(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:25565", "listen address")
	ready := fs.String("ready", "", "ready file path")
	proxyV2 := fs.Bool("proxy-v2", false, "consume a PROXY v2 header first")
	duration := fs.Duration("duration", 10*time.Second, "how long to send downstream data")
	tcpCC := fs.String("tcp-cc", "", "Linux TCP congestion control for the plain path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w := perf.DefaultWorkload()
	w.Duration = *duration
	return perf.RunServer(ctx, perf.ServerOptions{
		Listen:   *listen,
		Ready:    *ready,
		ProxyV2:  *proxyV2,
		TCPCC:    *tcpCC,
		Workload: w,
	})
}

func runGost(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gost", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:18443", "KCP listen address")
	upstream := fs.String("upstream", "127.0.0.1:25566", "fixed upstream address")
	ready := fs.String("ready", "", "ready file path")
	key := fs.String("key", "", "KCP key")
	fecData := fs.Int("fec-data", 10, "KCP data shards")
	fecParity := fs.Int("fec-parity", 3, "KCP parity shards")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return perf.RunGost(ctx, perf.GostOptions{
		Listen:    *listen,
		Upstream:  *upstream,
		Key:       *key,
		FECData:   *fecData,
		FECParity: *fecParity,
		Ready:     *ready,
	})
}

func runProxy(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:25565", "proxy listen address")
	tunnel := fs.String("tunnel", "127.0.0.1:18443", "KCP tunnel endpoint")
	ready := fs.String("ready", "", "ready file path")
	key := fs.String("key", "", "KCP key")
	fecData := fs.Int("fec-data", 10, "KCP data shards")
	fecParity := fs.Int("fec-parity", 3, "KCP parity shards")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return perf.RunProxy(ctx, perf.ProxyOptions{
		Listen:    *listen,
		Tunnel:    *tunnel,
		Key:       *key,
		FECData:   *fecData,
		FECParity: *fecParity,
		Ready:     *ready,
	})
}
