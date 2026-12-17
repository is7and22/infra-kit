package extproc

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"

	configPb "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extProcPb "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/picker"
)

type fakePicker struct {
	mu       sync.Mutex
	sessions []string
	panicky  bool
}

func (f *fakePicker) Pick(session string) picker.Decision {
	f.mu.Lock()
	f.sessions = append(f.sessions, session)
	f.mu.Unlock()
	if f.panicky {
		panic("測試用 panic")
	}
	return picker.Decision{
		Endpoint:       "192.0.2.11:8000",
		Candidates:     []picker.Candidate{{Address: "192.0.2.11:8000", Score: 1}, {Address: "192.0.2.12:8001", Score: 2.5}},
		SessionPresent: session != "",
		Sticky:         session != "",
	}
}

func (f *fakePicker) Admit(priority string) picker.Admission {
	return picker.Admission{Priority: priority}
}

func (f *fakePicker) Fallback(session, reason string) picker.Decision {
	return picker.Decision{Endpoint: "192.0.2.13:8000", Fallback: true, FallbackReason: reason}
}

func start(t *testing.T, p Picker) (extProcPb.ExternalProcessorClient, *tracetest.SpanRecorder) {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	extProcPb.RegisterExternalProcessorServer(gs, &Server{
		Picker: p, SessionHeader: "x-session-id", Tracer: tp.Tracer("test"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return extProcPb.NewExternalProcessorClient(conn), rec
}

func headers(kv ...string) *extProcPb.ProcessingRequest {
	var hs []*configPb.HeaderValue
	for i := 0; i < len(kv); i += 2 {
		hs = append(hs, &configPb.HeaderValue{Key: kv[i], RawValue: []byte(kv[i+1])})
	}
	return &extProcPb.ProcessingRequest{Request: &extProcPb.ProcessingRequest_RequestHeaders{
		RequestHeaders: &extProcPb.HttpHeaders{Headers: &configPb.HeaderMap{Headers: hs}},
	}}
}

func destination(t *testing.T, r *extProcPb.ProcessingResponse) string {
	t.Helper()
	h := r.GetRequestHeaders()
	if h == nil {
		t.Fatalf("預期 request_headers 回覆，實際 %T", r.Response)
	}
	for _, o := range h.GetResponse().GetHeaderMutation().GetSetHeaders() {
		if o.Header.Key == DestinationEndpointKey {
			return string(o.Header.RawValue)
		}
	}
	return ""
}

// 一整筆請求：目的地標頭、body 逐塊原樣回送（含 end_of_stream）、trailers 有回覆、span 屬性。
func TestFullStreamEchoesBodyAndSetsDestination(t *testing.T) {
	c, rec := start(t, &fakePicker{})
	st, err := c.Process(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	send := func(r *extProcPb.ProcessingRequest) *extProcPb.ProcessingResponse {
		t.Helper()
		if err := st.Send(r); err != nil {
			t.Fatal(err)
		}
		resp, err := st.Recv()
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if got := destination(t, send(headers(":path", "/v1/chat/completions", "X-Session-Id", "abc",
		"traceparent", "00-"+traceID+"-00f067aa0ba902b7-01"))); got != "192.0.2.11:8000" {
		t.Fatalf("目的地 %q", got)
	}
	big := bytes.Repeat([]byte("x"), bodyByteLimit+10) // 超過上限要切塊，接回來要一樣
	var echoed []byte
	if err := st.Send(&extProcPb.ProcessingRequest{Request: &extProcPb.ProcessingRequest_RequestBody{
		RequestBody: &extProcPb.HttpBody{Body: big, EndOfStream: true}}}); err != nil {
		t.Fatal(err)
	}
	var lastEOS bool
	for len(echoed) < len(big) {
		r, err := st.Recv()
		if err != nil {
			t.Fatal(err)
		}
		sr := r.GetRequestBody().GetResponse().GetBodyMutation().GetStreamedResponse()
		echoed = append(echoed, sr.Body...)
		lastEOS = sr.EndOfStream
	}
	if !bytes.Equal(echoed, big) || !lastEOS {
		t.Fatalf("request body 回送不一致（%d/%d bytes，eos=%v）", len(echoed), len(big), lastEOS)
	}
	if r := send(&extProcPb.ProcessingRequest{Request: &extProcPb.ProcessingRequest_ResponseHeaders{
		ResponseHeaders: &extProcPb.HttpHeaders{}}}); r.GetResponseHeaders() == nil {
		t.Fatalf("response_headers 沒有回覆：%T", r.Response)
	}
	chunks := []string{"data: {\"i\":0}\n\n", "data: {\"i\":1}\n\n", ""}
	for i, ch := range chunks {
		eos := i == len(chunks)-1
		r := send(&extProcPb.ProcessingRequest{Request: &extProcPb.ProcessingRequest_ResponseBody{
			ResponseBody: &extProcPb.HttpBody{Body: []byte(ch), EndOfStream: eos}}})
		sr := r.GetResponseBody().GetResponse().GetBodyMutation().GetStreamedResponse()
		if string(sr.Body) != ch || sr.EndOfStream != eos {
			t.Fatalf("第 %d 塊回送 %q eos=%v，預期 %q eos=%v", i, sr.Body, sr.EndOfStream, ch, eos)
		}
	}
	if r := send(&extProcPb.ProcessingRequest{Request: &extProcPb.ProcessingRequest_ResponseTrailers{
		ResponseTrailers: &extProcPb.HttpTrailers{}}}); r.GetResponseTrailers() == nil {
		t.Fatalf("response_trailers 沒有回覆：%T", r.Response)
	}
	_ = st.CloseSend()

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("預期 1 個 span，實際 %d", len(spans))
	}
	sp := spans[0]
	if sp.SpanContext().TraceID().String() != traceID {
		t.Fatalf("span 沒接上請求的 trace：%s", sp.SpanContext().TraceID())
	}
	attrs := map[attribute.Key]attribute.Value{}
	for _, a := range sp.Attributes() {
		attrs[a.Key] = a.Value
	}
	if attrs["endpoint_picker.selected"].AsString() != "192.0.2.11:8000" ||
		!attrs["endpoint_picker.sticky"].AsBool() || !attrs["endpoint_picker.session"].AsBool() ||
		attrs["endpoint_picker.fallback"].AsBool() {
		t.Fatalf("span 屬性不對：%v", attrs)
	}
	if got := attrs["endpoint_picker.scores"].AsStringSlice(); len(got) != 2 || got[1] != "192.0.2.12:8001=2.50" {
		t.Fatalf("scores 屬性不對：%v", got)
	}
}

// 處理 request headers 時 panic：這筆照樣拿到目的地（退路），行程與其他 stream 不受影響。
func TestPanicInPickStillReturnsDestination(t *testing.T) {
	fp := &fakePicker{panicky: true}
	c, rec := start(t, fp)
	for i := 0; i < 2; i++ {
		st, err := c.Process(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Send(headers(":path", "/v1/chat/completions")); err != nil {
			t.Fatal(err)
		}
		r, err := st.Recv()
		if err != nil {
			t.Fatalf("第 %d 條 stream：%v", i+1, err)
		}
		if got := destination(t, r); got != "192.0.2.13:8000" {
			t.Fatalf("panic 後應走退路回 192.0.2.13:8000，實際 %q", got)
		}
		_ = st.CloseSend()
	}
	if n := len(rec.Ended()); n != 2 {
		t.Fatalf("panic 時 span 也要結束，預期 2 個，實際 %d", n)
	}
}

func TestSessionHeaderIsCaseInsensitive(t *testing.T) {
	fp := &fakePicker{}
	c, _ := start(t, fp)
	st, _ := c.Process(context.Background())
	_ = st.Send(headers("X-SESSION-ID", "S1"))
	if _, err := st.Recv(); err != nil {
		t.Fatal(err)
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.sessions) != 1 || fp.sessions[0] != "S1" {
		t.Fatalf("session 值 %v", fp.sessions)
	}
}
