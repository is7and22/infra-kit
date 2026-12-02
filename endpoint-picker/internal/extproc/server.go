/*
Copyright 2025 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// 出處：kubernetes-sigs/gateway-api-inference-extension v1.6.2
// （commit 50872e0605d89e73a50d0dd6d4137d80440f623d）的
// pkg/lwepp/handlers/server.go、request.go 與 pkg/common/envoy/chunking.go、headers.go。
// 授權全文見 endpoint-picker/third_party/LICENSE-gateway-api-inference-extension。
//
// infra-kit 的修改：
//   - 實例來源由 Kubernetes 的 InferencePool／Pod 改成 picker.Picker（設定檔加輪詢）
//   - 在收到 request headers 時就選實例並回覆，不等 body；body 收到一塊回送一塊
//   - 拿掉 conformance 測試用的標頭與 subset filter
//   - response headers 回空的 HeadersResponse（不回送原標頭）；trailers 也回覆
//   - 每次決策寫一筆 OTel span；每條 stream 各自 recover panic

package extproc

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"

	configPb "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extProcPb "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	grpcCodes "google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/picker"
)

const (
	// DestinationEndpointKey 是閘道讀目的地的標頭，也是 envoy.lb 動態 metadata 的鍵。
	DestinationEndpointKey       = "x-gateway-destination-endpoint"
	destinationEndpointNamespace = "envoy.lb"
	// bodyByteLimit 是回送 body 時一塊的上限（沿用上游）。
	bodyByteLimit = 62000
)

// Picker 是 Server 需要的選擇器。
type Picker interface {
	Pick(session string) picker.Decision
	Fallback(session, reason string) picker.Decision
}

// Server 實作 Envoy ExternalProcessor。
type Server struct {
	extProcPb.UnimplementedExternalProcessorServer
	Picker        Picker
	SessionHeader string // 小寫
	Tracer        trace.Tracer
	Log           *slog.Logger
}

// Process 處理一筆請求的整條 ext_proc stream。
// 回應的內容一塊收一塊送：standalone 的 agentgateway 固定把 body 全部送過來，
// picker 不回送，閘道就不往下送。
func (s *Server) Process(srv extProcPb.ExternalProcessor_ProcessServer) (err error) {
	defer func() {
		// 一條 stream 出錯不拖垮整個行程。選實例本身的 panic 在 picker 裡已經走退路；
		// 走到這裡的是回送 body 這類錯誤，這筆請求失敗，其他 stream 不受影響。
		if r := recover(); r != nil {
			s.Log.Error("ext_proc stream panic", "panic", r)
			err = status.Errorf(grpcCodes.Internal, "endpoint-picker 內部錯誤")
		}
	}()
	ctx := srv.Context()
	for {
		req, recvErr := srv.Recv()
		if errors.Is(recvErr, io.EOF) || status.Code(recvErr) == grpcCodes.Canceled {
			return nil
		}
		if recvErr != nil {
			return status.Errorf(grpcCodes.Unknown, "cannot receive stream request: %v", recvErr)
		}

		var resps []*extProcPb.ProcessingResponse
		switch v := req.Request.(type) {
		case *extProcPb.ProcessingRequest_RequestHeaders:
			resps = append(resps, s.safeRequestHeaders(ctx, v))
		case *extProcPb.ProcessingRequest_RequestBody:
			for _, cr := range buildChunkedBodyResponses(v.RequestBody.Body, v.RequestBody.EndOfStream) {
				resps = append(resps, &extProcPb.ProcessingResponse{
					Response: &extProcPb.ProcessingResponse_RequestBody{RequestBody: &extProcPb.BodyResponse{Response: cr}},
				})
			}
		case *extProcPb.ProcessingRequest_RequestTrailers:
			resps = append(resps, &extProcPb.ProcessingResponse{
				Response: &extProcPb.ProcessingResponse_RequestTrailers{RequestTrailers: &extProcPb.TrailersResponse{}},
			})
		case *extProcPb.ProcessingRequest_ResponseHeaders:
			resps = append(resps, &extProcPb.ProcessingResponse{
				Response: &extProcPb.ProcessingResponse_ResponseHeaders{ResponseHeaders: &extProcPb.HeadersResponse{}},
			})
		case *extProcPb.ProcessingRequest_ResponseBody:
			for _, cr := range buildChunkedBodyResponses(v.ResponseBody.Body, v.ResponseBody.EndOfStream) {
				resps = append(resps, &extProcPb.ProcessingResponse{
					Response: &extProcPb.ProcessingResponse_ResponseBody{ResponseBody: &extProcPb.BodyResponse{Response: cr}},
				})
			}
		case *extProcPb.ProcessingRequest_ResponseTrailers:
			resps = append(resps, &extProcPb.ProcessingResponse{
				Response: &extProcPb.ProcessingResponse_ResponseTrailers{ResponseTrailers: &extProcPb.TrailersResponse{}},
			})
		default:
			s.Log.Debug("忽略的 ext_proc 訊息", "type", v)
		}
		for _, r := range resps {
			if err := srv.Send(r); err != nil {
				return status.Errorf(grpcCodes.Unknown, "failed to send response back to gateway: %v", err)
			}
		}
	}
}

// headerCarrier 讓 OTel 從請求標頭取 traceparent，span 接上請求的 trace。
type headerCarrier map[string]string

func (c headerCarrier) Get(k string) string { return c[strings.ToLower(k)] }
func (c headerCarrier) Set(k, v string)     { c[strings.ToLower(k)] = v }
func (c headerCarrier) Keys() []string {
	ks := make([]string, 0, len(c))
	for k := range c {
		ks = append(ks, k)
	}
	return ks
}

// safeRequestHeaders 在處理 request headers 時 panic 也回一個目的地（退路），
// 讓這筆請求照樣送達。
func (s *Server) safeRequestHeaders(ctx context.Context, v *extProcPb.ProcessingRequest_RequestHeaders) (resp *extProcPb.ProcessingResponse) {
	defer func() {
		if r := recover(); r != nil {
			s.Log.Error("處理 request headers 時 panic，走退路", "panic", r)
			resp = destinationResponse(s.Picker.Fallback("", picker.ReasonPanic).Endpoint)
		}
	}()
	return s.handleRequestHeaders(ctx, v)
}

func (s *Server) handleRequestHeaders(ctx context.Context, v *extProcPb.ProcessingRequest_RequestHeaders) *extProcPb.ProcessingResponse {
	hdr := headerCarrier{}
	if v.RequestHeaders != nil && v.RequestHeaders.Headers != nil {
		for _, h := range v.RequestHeaders.Headers.Headers {
			hdr[strings.ToLower(h.Key)] = getHeaderValue(h)
		}
	}
	ctx = propagation.TraceContext{}.Extract(ctx, hdr)
	_, span := s.Tracer.Start(ctx, "endpoint_picker.pick", trace.WithSpanKind(trace.SpanKindInternal))
	defer span.End()

	d := s.Picker.Pick(hdr[s.SessionHeader])

	scores := make([]string, 0, len(d.Candidates))
	for _, c := range d.Candidates {
		scores = append(scores, c.Address+"="+formatScore(c.Score))
	}
	span.SetAttributes(
		attribute.String("endpoint_picker.selected", d.Endpoint),
		attribute.StringSlice("endpoint_picker.scores", scores),
		attribute.Bool("endpoint_picker.session", d.SessionPresent),
		attribute.Bool("endpoint_picker.sticky", d.Sticky),
		attribute.Bool("endpoint_picker.fallback", d.Fallback),
	)
	if d.Fallback {
		span.SetAttributes(attribute.String("endpoint_picker.fallback_reason", d.FallbackReason))
	}
	if d.Endpoint == "" {
		span.SetStatus(codes.Error, "no endpoint")
	}
	return destinationResponse(d.Endpoint)
}

// destinationResponse 回覆 request headers：設目的地標頭。endpoint 是空的就不設，閘道回 503。
func destinationResponse(endpoint string) *extProcPb.ProcessingResponse {
	if endpoint == "" {
		return &extProcPb.ProcessingResponse{
			Response: &extProcPb.ProcessingResponse_RequestHeaders{RequestHeaders: &extProcPb.HeadersResponse{}},
		}
	}
	return &extProcPb.ProcessingResponse{
		Response: &extProcPb.ProcessingResponse_RequestHeaders{
			RequestHeaders: &extProcPb.HeadersResponse{
				Response: &extProcPb.CommonResponse{
					ClearRouteCache: true,
					HeaderMutation: &extProcPb.HeaderMutation{
						SetHeaders: []*configPb.HeaderValueOption{{
							Header: &configPb.HeaderValue{Key: DestinationEndpointKey, RawValue: []byte(endpoint)},
						}},
					},
				},
			},
		},
		DynamicMetadata: &structpb.Struct{
			Fields: map[string]*structpb.Value{
				destinationEndpointNamespace: structpb.NewStructValue(&structpb.Struct{
					Fields: map[string]*structpb.Value{
						DestinationEndpointKey: structpb.NewStringValue(endpoint),
					},
				}),
			},
		},
	}
}

func formatScore(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// buildChunkedBodyResponses 把一塊 body 原樣回送，超過上限時切塊。沿用上游。
func buildChunkedBodyResponses(body []byte, setEos bool) []*extProcPb.CommonResponse {
	mk := func(b []byte, eos bool) *extProcPb.CommonResponse {
		return &extProcPb.CommonResponse{
			BodyMutation: &extProcPb.BodyMutation{
				Mutation: &extProcPb.BodyMutation_StreamedResponse{
					StreamedResponse: &extProcPb.StreamedBodyResponse{Body: b, EndOfStream: eos},
				},
			},
		}
	}
	if len(body) == 0 {
		return []*extProcPb.CommonResponse{mk(body, setEos)}
	}
	var out []*extProcPb.CommonResponse
	for start := 0; start < len(body); {
		n := min(len(body)-start, bodyByteLimit)
		end := start + n
		out = append(out, mk(body[start:end], setEos && end >= len(body)))
		start = end
	}
	return out
}

func getHeaderValue(h *configPb.HeaderValue) string {
	if len(h.RawValue) > 0 {
		return string(h.RawValue)
	}
	return h.Value
}
