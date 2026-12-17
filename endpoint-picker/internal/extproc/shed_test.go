package extproc

// 飽和時依優先序丟請求：用真的 picker 與假 vLLM 跑，只把閘道換成直接講 ext_proc 的 gRPC 用戶端。
// 回 ImmediateResponse 就是閘道不轉發；回目的地標頭就是轉發到那個實例。

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	extProcPb "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typePb "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/config"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/fakevllm"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/picker"
)

type shedEnv struct {
	c     extProcPb.ExternalProcessorClient
	p     *picker.Picker
	fakes []*fakevllm.Server
	addrs []string
	rec   *tracetest.SpanRecorder
}

func f64(v float64) *float64 { return &v }

// newShedEnv 起兩個生成式假實例、真的 picker 與 ext_proc 服務。mod 可改設定。
func newShedEnv(t *testing.T, mod func(*config.Config)) *shedEnv {
	t.Helper()
	e := &shedEnv{}
	cfg := config.Default()
	cfg.Poll.Timeout = 500 * time.Millisecond
	cfg.Shedding.SourceHeader = "x-caller"
	cfg.Shedding.SourcePriority = map[string]string{"batch-job": "sheddable"}
	cfg.Shedding.RetryAfter = 7
	for i, h := range []string{"h1", "h2"} {
		f := fakevllm.New(h, 1, 0)
		s := httptest.NewServer(f)
		t.Cleanup(s.Close)
		a := strings.TrimPrefix(s.URL, "http://")
		e.fakes, e.addrs = append(e.fakes, f), append(e.addrs, a)
		cfg.Instances = append(cfg.Instances, config.Instance{Address: a, Kind: config.Generative, Host: h, GPU: i})
	}
	if mod != nil {
		mod(&cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.p = picker.New(cfg, log)
	e.rec = tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(e.rec))
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	extProcPb.RegisterExternalProcessorServer(gs, &Server{
		Picker: e.p, SessionHeader: "x-session-id",
		SourceHeader: strings.ToLower(cfg.Shedding.SourceHeader), SourcePriority: cfg.Shedding.SourcePriority,
		RetryAfter: cfg.Shedding.RetryAfter, Tracer: tp.Tracer("test"), Log: log,
	})
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	e.c = extProcPb.NewExternalProcessorClient(conn)
	return e
}

func withQueueThreshold(n float64) func(*config.Config) {
	return func(c *config.Config) { c.Shedding.WaitingThreshold = f64(n) }
}

// set 設兩個實例的排隊數，輪詢一次讓它生效。
func (e *shedEnv) set(waiting ...float64) {
	for i, w := range waiting {
		e.fakes[i].Set(fakevllm.Metrics{Waiting: w})
	}
	e.p.Poll(context.Background())
}

// send 送一筆 request headers，回傳閘道會拿到的回覆。
func (e *shedEnv) send(t *testing.T, kv ...string) *extProcPb.ProcessingResponse {
	t.Helper()
	st, err := e.c.Process(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.CloseSend() }()
	if err := st.Send(headers(append([]string{":path", "/v1/chat/completions"}, kv...)...)); err != nil {
		t.Fatal(err)
	}
	r, err := st.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// forwarded 斷言這筆被轉發（有目的地、沒有 429），回傳目的地。
func forwarded(t *testing.T, r *extProcPb.ProcessingResponse, what string) string {
	t.Helper()
	if ir := r.GetImmediateResponse(); ir != nil {
		t.Fatalf("%s：預期轉發，實際回 %d", what, ir.GetStatus().GetCode())
	}
	d := destination(t, r)
	if d == "" {
		t.Fatalf("%s：預期轉發，實際沒有目的地", what)
	}
	return d
}

// shed 斷言這筆回 429 且帶 Retry-After，閘道不轉發。
func shed(t *testing.T, r *extProcPb.ProcessingResponse, what string) {
	t.Helper()
	ir := r.GetImmediateResponse()
	if ir == nil {
		t.Fatalf("%s：預期 429，實際轉發（%T）", what, r.Response)
	}
	if ir.GetStatus().GetCode() != typePb.StatusCode_TooManyRequests {
		t.Fatalf("%s：狀態碼 %v", what, ir.GetStatus().GetCode())
	}
	ra := ""
	for _, h := range ir.GetHeaders().GetSetHeaders() {
		if strings.EqualFold(h.Header.Key, "retry-after") {
			ra = string(h.Header.RawValue)
		}
	}
	if ra != "7" {
		t.Fatalf("%s：Retry-After %q，預期 7", what, ra)
	}
}

// 驗收 1：兩個實例都排隊 ≥ N，sheddable 回 429；standard、critical 照轉發。
func TestSaturatedShedsOnlySheddable(t *testing.T) {
	e := newShedEnv(t, withQueueThreshold(4))
	e.set(4, 9)
	shed(t, e.send(t, "x-inference-priority", "sheddable"), "sheddable")
	shed(t, e.send(t, "X-Inference-Priority", "SHEDDABLE"), "大寫的 sheddable")
	forwarded(t, e.send(t, "x-inference-priority", "standard"), "standard")
	forwarded(t, e.send(t, "x-inference-priority", "critical"), "critical")
	forwarded(t, e.send(t), "沒帶優先序（standard）")
	forwarded(t, e.send(t, "x-inference-priority", "urgent"), "不認得的值（standard）")
	got := e.p.ShedCounts()
	if got["sheddable"] != 2 || got["standard"] != 0 || got["critical"] != 0 {
		t.Fatalf("丟棄計數 %v", got)
	}
	if !e.p.Saturated() {
		t.Fatal("Saturated() 應為 true")
	}
}

// KV cache 門檻也能單獨判定飽和；critical 永遠不丟。
func TestKVCacheThresholdSaturates(t *testing.T) {
	e := newShedEnv(t, func(c *config.Config) { c.Shedding.KVCacheThreshold = f64(0.95) })
	for _, f := range e.fakes {
		f.Set(fakevllm.Metrics{KVCache: 0.97})
	}
	e.p.Poll(context.Background())
	shed(t, e.send(t, "x-inference-priority", "sheddable"), "KV cache 滿時 sheddable")
	forwarded(t, e.send(t, "x-inference-priority", "critical"), "KV cache 滿時 critical")
}

// 驗收 2：只有一個實例 ≥ N，sheddable 被轉發到另一個。
func TestOneFullInstanceIsNotSaturation(t *testing.T) {
	e := newShedEnv(t, withQueueThreshold(4))
	e.set(10, 0)
	if d := forwarded(t, e.send(t, "x-inference-priority", "sheddable"), "只有一台滿"); d != e.addrs[1] {
		t.Fatalf("應送到閒的 %s，實際 %s", e.addrs[1], d)
	}
	if e.p.Saturated() {
		t.Fatal("只有一台滿不算飽和")
	}
}

// 讀不到指標的實例不算進「全部」：另一台滿了就算飽和。
func TestUnhealthyInstanceExcludedFromSaturation(t *testing.T) {
	e := newShedEnv(t, withQueueThreshold(4))
	e.fakes[0].Set(fakevllm.Metrics{Status: 500})
	e.fakes[1].Set(fakevllm.Metrics{Waiting: 5})
	for i := 0; i < 3; i++ {
		e.p.Poll(context.Background())
	}
	shed(t, e.send(t, "x-inference-priority", "sheddable"), "健康的那台滿")
}

// 驗收 3：所有實例都讀不到指標（狀況未知），sheddable 照轉發。
// 全部摘除時用 round_robin（舊行為），只看飽和判斷；預設的拒收見 TestAllRemovedReturns503。
func TestAllUnknownIsNotSaturation(t *testing.T) {
	e := newShedEnv(t, func(c *config.Config) {
		withQueueThreshold(1)(c)
		c.Fallback.WhenAllRemoved = config.RoundRobin
	})
	for _, f := range e.fakes {
		f.Set(fakevllm.Metrics{Status: 500})
	}
	for i := 0; i < 3; i++ {
		e.p.Poll(context.Background())
	}
	forwarded(t, e.send(t, "x-inference-priority", "sheddable"), "全部讀不到指標")
	// 第一次輪詢之前也是未知
	e2 := newShedEnv(t, withQueueThreshold(1))
	forwarded(t, e2.send(t, "x-inference-priority", "sheddable"), "第一次輪詢之前")
}

// 驗收 4：沒帶標頭時用呼叫來源對應；同時帶標頭時標頭優先。
func TestSourceMappingAndHeaderPrecedence(t *testing.T) {
	e := newShedEnv(t, withQueueThreshold(4))
	e.set(5, 5)
	shed(t, e.send(t, "x-caller", "batch-job"), "來源對應到 sheddable")
	shed(t, e.send(t, "X-Caller", "batch-job", "x-inference-priority", "bogus"), "標頭值不認得時退回來源對應")
	forwarded(t, e.send(t, "x-caller", "batch-job", "x-inference-priority", "critical"), "標頭 critical 優先於來源對應")
	forwarded(t, e.send(t, "x-caller", "Batch-Job"), "來源值大小寫不同、對不到（standard）")
}

// 驗收 5：沒設門檻時永遠不判飽和，sheddable 照評分轉發。
func TestNoThresholdNeverSheds(t *testing.T) {
	e := newShedEnv(t, nil)
	e.set(1000, 1000)
	forwarded(t, e.send(t, "x-inference-priority", "sheddable"), "沒設門檻")
	if e.p.Saturated() {
		t.Fatal("沒設門檻不應判飽和")
	}
}

// span 記優先序、是否飽和、是否丟掉。
func TestShedSpanAttributes(t *testing.T) {
	e := newShedEnv(t, withQueueThreshold(4))
	e.set(5, 5)
	shed(t, e.send(t, "x-inference-priority", "sheddable"), "sheddable")
	spans := e.rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("span 數 %d", len(spans))
	}
	attrs := map[string]string{}
	for _, a := range spans[0].Attributes() {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if attrs["endpoint_picker.priority"] != "sheddable" || attrs["endpoint_picker.saturated"] != "true" || attrs["endpoint_picker.shed"] != "true" {
		t.Fatalf("span 屬性 %v", attrs)
	}
}

// 生成式實例全部摘除（預設 reject）：任何優先序都回 503 帶 Retry-After，不轉發；
// span 記 fallback_reason 與 rejected。恢復一個後照評分轉發。
func TestAllRemovedReturns503(t *testing.T) {
	e := newShedEnv(t, withQueueThreshold(1))
	e.set(0, 0)
	for _, f := range e.fakes {
		f.Set(fakevllm.Metrics{Status: 500})
	}
	for i := 0; i < 3; i++ {
		e.p.Poll(context.Background())
	}
	for _, pr := range []string{"critical", "standard", "sheddable"} {
		ir := e.send(t, "x-inference-priority", pr).GetImmediateResponse()
		if ir == nil || ir.GetStatus().GetCode() != typePb.StatusCode_ServiceUnavailable {
			t.Fatalf("%s：預期立即回 503，實際 %v", pr, ir)
		}
		ra := ""
		for _, h := range ir.GetHeaders().GetSetHeaders() {
			if strings.EqualFold(h.Header.Key, "retry-after") {
				ra = string(h.Header.RawValue)
			}
		}
		if ra != "7" || !strings.Contains(string(ir.GetBody()), `"code":503`) {
			t.Fatalf("%s：Retry-After %q body %s", pr, ra, ir.GetBody())
		}
	}
	if n := e.p.RejectedCount(); n != 3 {
		t.Fatalf("拒收計數 %d，預期 3", n)
	}
	spans := e.rec.Ended()
	attrs := map[string]string{}
	for _, a := range spans[len(spans)-1].Attributes() {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if attrs["endpoint_picker.rejected"] != "true" || attrs["endpoint_picker.fallback_reason"] != picker.ReasonNoHealthy ||
		attrs["endpoint_picker.shed"] != "false" {
		t.Fatalf("span 屬性 %v", attrs)
	}
	e.fakes[1].Set(fakevllm.Metrics{})
	e.p.Poll(context.Background())
	if d := forwarded(t, e.send(t, "x-inference-priority", "sheddable"), "恢復一個後"); d != e.addrs[1] {
		t.Fatalf("恢復後應送到 %s，實際 %s", e.addrs[1], d)
	}
}

// 起動後第一輪輪詢之前：不拒收，走退路轉發。
func TestBeforeFirstPollNot503(t *testing.T) {
	e := newShedEnv(t, nil)
	forwarded(t, e.send(t), "第一次輪詢之前")
}
