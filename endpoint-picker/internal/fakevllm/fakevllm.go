// Package fakevllm 是測試用的假 vLLM：/metrics 回可調的指標，
// /v1/chat/completions 回固定塊數的 SSE 串流（請求標頭 x-fake-chunks 可改這一筆的塊數）。
// 單元測試與端到端測試共用。
package fakevllm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Metrics 是 /metrics 要回的值。Omit 列出的指標不輸出（模擬 vLLM 改名）；
// Status 非 0 時 /metrics 直接回這個 HTTP 狀態碼。
type Metrics struct {
	Running float64  `json:"running"`
	Waiting float64  `json:"waiting"`
	KVCache float64  `json:"kv_cache"`
	Omit    []string `json:"omit,omitempty"`
	Status  int      `json:"status,omitempty"`
}

// Server 是一個假 vLLM 實例。
type Server struct {
	Name     string
	Chunks   int
	Interval time.Duration

	mu       sync.Mutex
	m        Metrics
	requests int
	streams  Streams
}

// Streams 記錄串流怎麼結束：送完，或用戶端（閘道）先關掉連線。
type Streams struct {
	Completed           int   `json:"completed"`
	Cancelled           int   `json:"cancelled"`
	LastCancelUnixMilli int64 `json:"last_cancel_unix_ms"` // 最後一次看到連線關閉的時間
}

// New 建立假 vLLM。
func New(name string, chunks int, interval time.Duration) *Server {
	return &Server{Name: name, Chunks: chunks, Interval: interval}
}

// Set 設定 /metrics 要回的值。
func (s *Server) Set(m Metrics) {
	s.mu.Lock()
	s.m = m
	s.mu.Unlock()
}

// Requests 回傳收過幾筆 /v1/chat/completions。
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// Streams 回傳串流結束方式的統計。
func (s *Server) Streams() Streams {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams
}

func (s *Server) cancelled() {
	s.mu.Lock()
	s.streams.Cancelled++
	s.streams.LastCancelUnixMilli = time.Now().UnixMilli()
	s.mu.Unlock()
}

// Chunk 回傳第 i 塊 SSE 的內容。直連與經閘道比對時用。
func (s *Server) Chunk(i int) string {
	return fmt.Sprintf("data: {\"from\":%q,\"i\":%d}\n\n", s.Name, i)
}

// ServeHTTP 實作 http.Handler。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/metrics":
		s.mu.Lock()
		m := s.m
		s.mu.Unlock()
		if m.Status != 0 {
			http.Error(w, "fake error", m.Status)
			return
		}
		omit := map[string]bool{}
		for _, o := range m.Omit {
			omit[o] = true
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		line := func(name, help, typ string, v float64) {
			if omit[name] {
				return
			}
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s{engine=\"0\",model_name=\"%s\"} %g\n",
				name, help, name, typ, name, s.Name, v)
		}
		line("vllm:num_requests_running", "Number of requests in model execution batches.", "gauge", m.Running)
		line("vllm:num_requests_waiting", "Number of requests waiting to be processed.", "gauge", m.Waiting)
		line("vllm:kv_cache_usage_perc", "KV-cache usage. 1 means 100 percent usage.", "gauge", m.KVCache)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/metrics":
		var m Metrics
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.Set(m)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/requests":
		fmt.Fprintf(w, "%d\n", s.Requests())
	case r.Method == http.MethodGet && r.URL.Path == "/admin/streams":
		s.mu.Lock()
		st := s.streams
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		s.mu.Lock()
		s.requests++
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Served-By", s.Name)
		w.WriteHeader(http.StatusOK)
		f, _ := w.(http.Flusher)
		chunks := s.Chunks
		if n, err := strconv.Atoi(r.Header.Get("x-fake-chunks")); err == nil && n > 0 {
			chunks = n
		}
		for i := 0; i < chunks; i++ {
			if i > 0 {
				select {
				case <-r.Context().Done():
					s.cancelled()
					return
				case <-time.After(s.Interval):
				}
			}
			if _, err := fmt.Fprint(w, s.Chunk(i)); err != nil {
				s.cancelled()
				return
			}
			if f != nil {
				f.Flush()
			}
		}
		s.mu.Lock()
		s.streams.Completed++
		s.mu.Unlock()
	default:
		http.NotFound(w, r)
	}
}
