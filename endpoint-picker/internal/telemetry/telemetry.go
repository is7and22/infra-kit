// Package telemetry 依 OTEL_* 環境變數設定 trace 匯出，與 infra-kit otel/ 的約定相同：
// OTEL_SERVICE_NAME、OTEL_RESOURCE_ATTRIBUTES、OTEL_EXPORTER_OTLP_ENDPOINT（本機 Collector 的 HTTP 埠）。
// 只送 traces；OTEL_TRACES_EXPORTER=none 或沒設 OTEL_EXPORTER_OTLP_ENDPOINT 時不匯出。
package telemetry

import (
	"context"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Setup 回傳 tracer 與收尾函式。enabled 為 false 表示沒有匯出。
func Setup(ctx context.Context) (tracer trace.Tracer, shutdown func(context.Context) error, enabled bool, err error) {
	noopShutdown := func(context.Context) error { return nil }
	if os.Getenv("OTEL_TRACES_EXPORTER") == "none" ||
		(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" && os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") == "") {
		return noop.NewTracerProvider().Tracer("endpoint-picker"), noopShutdown, false, nil
	}
	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	// resource.Default 讀 OTEL_SERVICE_NAME 與 OTEL_RESOURCE_ATTRIBUTES
	res, err := resource.Merge(resource.Default(), resource.Environment())
	if err != nil {
		return nil, nil, false, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return tp.Tracer("endpoint-picker"), tp.Shutdown, true, nil
}
