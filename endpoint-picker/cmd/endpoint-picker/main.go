// endpoint-picker：agentgateway standalone 的推論路由 endpoint picker。
//
// 子命令：
//
//	endpoint-picker serve --config picker.yaml           起 ext_proc gRPC 與狀態端點
//	endpoint-picker gateway-config --config picker.yaml  產出 agentgateway 設定到 stdout
//
// 結束碼：0 正常；2 參數、設定檔或環境錯（例如連接埠被占用）。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	extProcPb "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"google.golang.org/grpc"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/config"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/extproc"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/gwconfig"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/picker"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/telemetry"
)

const usage = `用法：
  endpoint-picker serve --config <picker.yaml>
  endpoint-picker gateway-config --config <picker.yaml>
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "gateway-config":
		err = gatewayConfig(os.Args[2:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "endpoint-picker:", err)
		os.Exit(2)
	}
}

func loadConfig(name string, args []string) (config.Config, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	path := fs.String("config", "", "picker 設定檔")
	if err := fs.Parse(args); err != nil {
		return config.Config{}, err
	}
	if *path == "" {
		return config.Config{}, errors.New("要給 --config")
	}
	return config.Load(*path)
}

func gatewayConfig(args []string) error {
	cfg, err := loadConfig("gateway-config", args)
	if err != nil {
		return err
	}
	out, err := gwconfig.Generate(cfg)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(out)
	return err
}

// writeMetrics 輸出 Prometheus 文字格式的飽和與丟棄計數。
func writeMetrics(w io.Writer, p *picker.Picker) {
	sat := 0
	if p.Saturated() {
		sat = 1
	}
	fmt.Fprintf(w, "# HELP endpoint_picker_saturated 1 when every usable generative instance is at a shedding threshold.\n")
	fmt.Fprintf(w, "# TYPE endpoint_picker_saturated gauge\nendpoint_picker_saturated %d\n", sat)
	fmt.Fprintf(w, "# HELP endpoint_picker_shed_total Requests answered with 429 instead of being forwarded, by priority.\n")
	fmt.Fprintf(w, "# TYPE endpoint_picker_shed_total counter\n")
	counts := p.ShedCounts()
	for _, pr := range config.Priorities {
		fmt.Fprintf(w, "endpoint_picker_shed_total{priority=%q} %d\n", pr, counts[pr])
	}
	fmt.Fprintf(w, "# HELP endpoint_picker_rejected_all_removed_total Requests answered with 503 because every generative instance was removed.\n")
	fmt.Fprintf(w, "# TYPE endpoint_picker_rejected_all_removed_total counter\nendpoint_picker_rejected_all_removed_total %d\n", p.RejectedCount())
}

func serve(args []string) error {
	cfg, err := loadConfig("serve", args)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tracer, shutdownTracing, tracing, err := telemetry.Setup(ctx)
	if err != nil {
		return fmt.Errorf("OTel 設定錯誤：%w", err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(c)
	}()

	p := picker.New(cfg, log)
	grpcLis, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen %s：%w", cfg.Listen, err)
	}
	statusLis, err := net.Listen("tcp", cfg.StatusListen)
	if err != nil {
		return fmt.Errorf("listen %s：%w", cfg.StatusListen, err)
	}

	gs := grpc.NewServer()
	extProcPb.RegisterExternalProcessorServer(gs, &extproc.Server{
		Picker:         p,
		SessionHeader:  strings.ToLower(cfg.Session.Header),
		SourceHeader:   strings.ToLower(cfg.Shedding.SourceHeader),
		SourcePriority: cfg.Shedding.SourcePriority,
		RetryAfter:     cfg.Shedding.RetryAfter,
		Tracer:         tracer,
		Log:            log,
	})

	// 就緒：gRPC 已在聽，且第一輪輪詢做完。沒有健康實例也算就緒（Pick 走退路或回 503），
	// 各實例的狀態看 /status。
	var polledOnce atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !polledOnce.Load() {
			http.Error(w, "第一輪輪詢還沒做完", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ready":                polledOnce.Load(),
			"any_scored":           p.AnyUsable(),
			"instances":            p.Status(),
			"tracing_exported":     tracing,
			"shedding_enabled":     cfg.Shedding.Enabled(),
			"saturated":            p.Saturated(),
			"shed":                 p.ShedCounts(),
			"when_all_removed":     cfg.Fallback.WhenAllRemoved,
			"rejected_all_removed": p.RejectedCount(),
		})
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		writeMetrics(w, p)
	})
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 2)
	go func() { errc <- gs.Serve(grpcLis) }()
	go func() { errc <- hs.Serve(statusLis) }()
	go p.Run(ctx, func() { polledOnce.Store(true) })
	log.Info("endpoint-picker 起來", "listen", cfg.Listen, "status_listen", cfg.StatusListen,
		"instances", len(cfg.Instances), "tracing_exported", tracing)

	select {
	case <-ctx.Done():
	case err = <-errc:
		log.Error("服務停止", "err", err)
	}
	stopped := make(chan struct{})
	go func() { gs.GracefulStop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		gs.Stop()
	}
	c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = hs.Shutdown(c)
	if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}
