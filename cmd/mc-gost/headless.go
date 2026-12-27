//go:build headless

// Command mc-gost headless is the pure-Go loopback proxy process driven by
// command-line flags and stdin EOF. It does not link Wails, a frontend, an HTTP
// server, or desktop settings.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"mc-gost/internal/config"
	"mc-gost/internal/discovery"
	"mc-gost/internal/gosttunnel"
	"mc-gost/internal/logging"
	"mc-gost/internal/proxy"
	"mc-gost/internal/security"
)

type headlessOptions struct {
	listenPort int
	overrides  config.Overrides
	watchStdin bool
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		os.Exit(runDoctor(os.Args[2:]))
	}
	os.Exit(runHeadless(os.Args[1:], os.Stdin, os.Stderr))
}

func parseHeadlessArgs(args []string) (headlessOptions, error) {
	fs := flag.NewFlagSet("mc-gost", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("listen-port", 25565, "local Minecraft listen port")
	overridesJSON := fs.String("overrides", "", "KCP tuning overrides as a JSON object")
	watchStdin := fs.Bool("watch-stdin", false, "exit when stdin reaches EOF or errors")
	if err := fs.Parse(args); err != nil {
		return headlessOptions{}, fmt.Errorf("invalid flags: %w", err)
	}
	if fs.NArg() != 0 {
		return headlessOptions{}, fmt.Errorf("invalid flags: unexpected argument %q", fs.Arg(0))
	}
	if *port < 1 || *port > 65535 {
		return headlessOptions{}, fmt.Errorf("invalid --listen-port %d: must be 1-65535", *port)
	}

	opts := headlessOptions{listenPort: *port, watchStdin: *watchStdin}
	overridesSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "overrides" {
			overridesSet = true
		}
	})
	if overridesSet {
		ov, err := config.ParseOverrides([]byte(*overridesJSON))
		if err != nil {
			return headlessOptions{}, err
		}
		opts.overrides = ov
	}
	return opts, nil
}

type headlessRuntime struct {
	log       *logging.Logger
	tunnels   *gosttunnel.Manager
	proxy     *proxy.Server
	ctx       context.Context
	cancel    context.CancelFunc
	dnsCheck  func(context.Context) security.DNSResult
	closeOnce sync.Once
}

func newHeadlessRuntime(opts headlessOptions, stderr io.Writer) *headlessRuntime {
	if stderr == nil {
		stderr = os.Stderr
	}
	log := logging.NewWriter(stderr)
	log.Infof("mc-gost headless %s starting", version)
	d := discovery.New(discovery.Options{})
	d.SetOverrides(opts.overrides)
	tunnels := gosttunnel.New(gosttunnel.Options{Logger: log})
	srv := proxy.New(proxy.Options{
		ListenAddr: fmt.Sprintf("127.0.0.1:%d", opts.listenPort),
		Logger:     log,
		Discovery:  d,
		Tunnels:    tunnels,
	})
	ctx, cancel := context.WithCancel(context.Background())
	return &headlessRuntime{
		log:     log,
		tunnels: tunnels,
		proxy:   srv,
		ctx:     ctx,
		cancel:  cancel,
		dnsCheck: func(ctx context.Context) security.DNSResult {
			return security.CheckDNSFilter(ctx, nil)
		},
	}
}

func (a *headlessRuntime) start() error {
	if err := a.proxy.Start(); err != nil {
		return err
	}
	go a.checkDNS()
	return nil
}

func (a *headlessRuntime) checkDNS() {
	res := a.dnsCheck(a.ctx)
	if res.OK || a.ctx.Err() != nil {
		return
	}
	detail := res.Detail
	if detail == "" {
		detail = "loopback test names did not resolve to 127.0.0.1"
	}
	a.log.Warnf("warning: DNS filter diagnostic failed (%s). %s", detail, security.DNSFilterBanner)
}

func (a *headlessRuntime) close() {
	a.closeOnce.Do(func() {
		a.cancel()
		_ = a.proxy.Close()
		a.tunnels.Close()
		a.log.Close()
	})
}

// watchStdin blocks until stdin reaches EOF or a read error, then calls
// onShutdown, or until ctx is canceled. Reads run on a helper goroutine so a
// cancellation never waits for a blocked Read to return.
func watchStdin(ctx context.Context, r io.Reader, onShutdown func()) {
	if r == nil || onShutdown == nil {
		return
	}
	result := make(chan error, 1)
	go func() {
		buf := make([]byte, 256)
		for {
			_, err := r.Read(buf)
			if err != nil {
				result <- err
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return
	case <-result:
		onShutdown()
	}
}

func runHeadless(args []string, stdin io.Reader, stderr io.Writer) int {
	if stderr == nil {
		stderr = io.Discard
	}
	opts, err := parseHeadlessArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "mc-gost: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := newHeadlessRuntime(opts, stderr)
	defer app.close()
	if err := app.start(); err != nil {
		fmt.Fprintf(stderr, "mc-gost: %v\n", err)
		return 1
	}

	shutdown := make(chan struct{})
	if opts.watchStdin {
		go watchStdin(ctx, stdin, func() { close(shutdown) })
	}

	select {
	case <-ctx.Done():
	case <-shutdown:
	}
	return 0
}
