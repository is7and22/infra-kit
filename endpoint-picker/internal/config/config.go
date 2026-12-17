// Package config 讀 endpoint-picker 的設定檔（YAML）。
//
// 每個數字都有預設值，設定檔只寫要改的。未知欄位一律報錯：拼錯欄位名時
// 預設值會默默生效，評分照跑、沒有錯誤訊息。
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Kind 是實例的模型類別。
type Kind string

const (
	// Generative 是生成式模型，picker 只替這一類選實例。
	Generative Kind = "generative"
	// Small 是向量、重排、編碼器這類小模型，只用來算同卡鄰居的負載。
	Small Kind = "small"
)

// Instance 是一個 vLLM 實例。同卡關係由 Host 加 GPU 相同推出。
type Instance struct {
	Address string `yaml:"address"` // ip:port，閘道轉發與 /metrics 都用它
	Kind    Kind   `yaml:"kind"`
	Host    string `yaml:"host"`
	GPU     int    `yaml:"gpu"`
}

// Card 回傳同卡比對用的鍵。
func (i Instance) Card() string { return i.Host + "/" + strconv.Itoa(i.GPU) }

// Poll 是輪詢 /metrics 的設定。
type Poll struct {
	Interval         time.Duration `yaml:"interval"`
	Timeout          time.Duration `yaml:"timeout"`
	FailureThreshold int           `yaml:"failure_threshold"` // 連續失敗幾次摘除
	Path             string        `yaml:"path"`
}

// Metrics 是 vLLM /metrics 的指標名稱。vLLM 改名時改這裡，不必改程式。
type Metrics struct {
	Running string `yaml:"running"`
	Waiting string `yaml:"waiting"`
	KVCache string `yaml:"kv_cache"`
}

// Cost 是各類模型的成本係數。
type Cost struct {
	Generative float64 `yaml:"generative"`
	Small      float64 `yaml:"small"`
}

// Scoring 是評分的權重與門檻。
type Scoring struct {
	RunningWeight    float64 `yaml:"running_weight"`
	WaitingWeight    float64 `yaml:"waiting_weight"`
	SentWeight       float64 `yaml:"sent_weight"`
	NeighborWeight   float64 `yaml:"neighbor_weight"`
	Cost             Cost    `yaml:"cost"`
	KVCacheThreshold float64 `yaml:"kv_cache_threshold"`
	KVCachePenalty   float64 `yaml:"kv_cache_penalty"`
}

// Session 是會話黏著的設定。
type Session struct {
	Header    string  `yaml:"header"`
	Tolerance float64 `yaml:"tolerance"`
}

// Gateway 是 gateway-config 子命令產出 agentgateway 設定用的值。
type Gateway struct {
	Namespace   string `yaml:"namespace"`
	Service     string `yaml:"service"`
	ServicePort int    `yaml:"service_port"`
	BindPort    int    `yaml:"bind_port"`
	PathPrefix  string `yaml:"path_prefix"`
	// RequestTimeout 寫進路由的 timeout.requestTimeout；0 是不寫（閘道不設上限）。
	RequestTimeout time.Duration `yaml:"request_timeout"`
}

// 優先序。請求標頭 x-inference-priority 帶的值，大小寫不分。
const (
	Critical  = "critical"
	Standard  = "standard"
	Sheddable = "sheddable"
)

// Priorities 照固定順序列出三級，給 /status 與指標用。
var Priorities = []string{Critical, Standard, Sheddable}

// ValidPriority 回傳 v（已轉小寫）是不是三級之一。
func ValidPriority(v string) bool { return v == Critical || v == Standard || v == Sheddable }

// Shedding 是飽和時丟請求的設定。兩個門檻都沒設時不判斷飽和，行為與沒有這段相同。
type Shedding struct {
	// WaitingThreshold：實例的排隊數 ≥ 這個值算滿。nil 是不看排隊數。
	WaitingThreshold *float64 `yaml:"waiting_threshold"`
	// KVCacheThreshold：實例的 KV cache 用量（0 到 1）≥ 這個值算滿。nil 是不看 KV cache。
	KVCacheThreshold *float64 `yaml:"kv_cache_threshold"`
	// RetryAfter：回 429 時 Retry-After 的秒數。
	RetryAfter int `yaml:"retry_after"`
	// SourceHeader：請求沒帶優先序標頭時，用這個標頭的值查 SourcePriority。空字串是不查。
	SourceHeader string `yaml:"source_header"`
	// SourcePriority：SourceHeader 的值（大小寫有分）→ 優先序。
	SourcePriority map[string]string `yaml:"source_priority"`
}

// Enabled 回傳有沒有設任何門檻。
func (s Shedding) Enabled() bool { return s.WaitingThreshold != nil || s.KVCacheThreshold != nil }

// 全部生成式實例都被摘除時的做法。
const (
	// Reject：立即回 503 加 Retry-After，不轉發。
	Reject = "reject"
	// RoundRobin：照舊在設定的生成式實例間輪流送（包括已摘除的）。
	RoundRobin = "round_robin"
)

// Fallback 是沒有可評分實例時的做法。
type Fallback struct {
	// WhenAllRemoved：每個生成式實例都曾輪詢成功、現在都因連續失敗被摘除時怎麼做。
	// 第一次輪詢成功之前、指標過期不在此列，一律輪流送。
	WhenAllRemoved string `yaml:"when_all_removed"`
}

// Config 是整份設定。
type Config struct {
	Listen       string     `yaml:"listen"`        // ext_proc gRPC
	StatusListen string     `yaml:"status_listen"` // /healthz、/readyz、/status
	Poll         Poll       `yaml:"poll"`
	Metrics      Metrics    `yaml:"metrics"`
	Scoring      Scoring    `yaml:"scoring"`
	Session      Session    `yaml:"session"`
	Gateway      Gateway    `yaml:"gateway"`
	Shedding     Shedding   `yaml:"shedding"`
	Fallback     Fallback   `yaml:"fallback"`
	Instances    []Instance `yaml:"instances"`
}

// Default 回傳全部預設值（不含實例）。
func Default() Config {
	return Config{
		Listen:       "127.0.0.1:9002",
		StatusListen: "127.0.0.1:9003",
		Poll: Poll{
			Interval:         time.Second,
			Timeout:          800 * time.Millisecond,
			FailureThreshold: 3,
			Path:             "/metrics",
		},
		Metrics: Metrics{
			Running: "vllm:num_requests_running",
			Waiting: "vllm:num_requests_waiting",
			KVCache: "vllm:kv_cache_usage_perc",
		},
		Scoring: Scoring{
			RunningWeight:    1,
			WaitingWeight:    2,
			SentWeight:       1,
			NeighborWeight:   1,
			Cost:             Cost{Generative: 1, Small: 0.1},
			KVCacheThreshold: 0.9,
			// 6 = 3 筆排隊的分量，且大於會話黏著的容忍差距 3：
			// KV cache 快滿的實例不會因為黏著而繼續收新會話。
			KVCachePenalty: 6,
		},
		Session: Session{Header: "x-session-id", Tolerance: 3},
		Gateway: Gateway{
			Namespace:   "default",
			Service:     "chat",
			ServicePort: 8000,
			BindPort:    8080,
			PathPrefix:  "/v1/chat/completions",
		},
		// 門檻不給預設值：要由部署依加壓數據訂。
		Shedding: Shedding{RetryAfter: 1},
		Fallback: Fallback{WhenAllRemoved: Reject},
	}
}

// Load 讀檔並驗證。
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(b)
}

// Parse 解析 YAML，未寫的欄位用預設值，未知欄位報錯。
func Parse(b []byte) (Config, error) {
	c := Default()
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("設定檔格式錯誤：%w", err)
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Validate 檢查設定的一致性。
func (c Config) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if c.Poll.Interval <= 0 {
		add("poll.interval 要大於 0")
	}
	if c.Poll.Timeout <= 0 || c.Poll.Timeout > c.Poll.Interval {
		add("poll.timeout 要大於 0 且不超過 poll.interval")
	}
	if c.Poll.FailureThreshold < 1 {
		add("poll.failure_threshold 至少 1")
	}
	if c.Metrics.Running == "" || c.Metrics.Waiting == "" || c.Metrics.KVCache == "" {
		add("metrics 的三個指標名稱都要有值")
	}
	s := c.Scoring
	for name, v := range map[string]float64{
		"running_weight": s.RunningWeight, "waiting_weight": s.WaitingWeight,
		"sent_weight": s.SentWeight, "neighbor_weight": s.NeighborWeight,
		"cost.generative": s.Cost.Generative, "cost.small": s.Cost.Small,
		"kv_cache_penalty": s.KVCachePenalty,
	} {
		if v < 0 {
			add("scoring.%s 不能是負數", name)
		}
	}
	if s.KVCacheThreshold < 0 || s.KVCacheThreshold > 1 {
		add("scoring.kv_cache_threshold 要在 0 到 1 之間")
	}
	if c.Session.Header == "" {
		add("session.header 不能是空的")
	}
	if c.Session.Tolerance < 0 {
		add("session.tolerance 不能是負數")
	}

	sh := c.Shedding
	// 門檻 0 等於只要讀得到指標就算滿，sheddable 一律回 429，沒有錯誤訊息；要關閉就不寫
	if sh.WaitingThreshold != nil && *sh.WaitingThreshold <= 0 {
		add("shedding.waiting_threshold 要大於 0（不啟用就不寫）")
	}
	if sh.KVCacheThreshold != nil && (*sh.KVCacheThreshold <= 0 || *sh.KVCacheThreshold > 1) {
		add("shedding.kv_cache_threshold 要大於 0、不超過 1（不啟用就不寫）")
	}
	if sh.RetryAfter < 1 {
		add("shedding.retry_after 至少 1（秒）")
	}
	if len(sh.SourcePriority) > 0 && sh.SourceHeader == "" {
		// 沒有標頭名，對應表永遠查不到，請求全算 standard，沒有錯誤訊息
		add("shedding.source_priority 有值時 shedding.source_header 不能是空的")
	}
	for k, v := range sh.SourcePriority {
		if !ValidPriority(strings.ToLower(v)) {
			add("shedding.source_priority[%q] %q 只能是 critical、standard 或 sheddable", k, v)
		}
	}
	if w := c.Fallback.WhenAllRemoved; w != Reject && w != RoundRobin {
		add("fallback.when_all_removed %q 只能是 reject 或 round_robin", w)
	}
	if c.Gateway.RequestTimeout < 0 {
		add("gateway.request_timeout 不能是負數")
	}

	seen := map[string]bool{}
	gen := 0
	for i, in := range c.Instances {
		host, port, err := net.SplitHostPort(in.Address)
		if err != nil || net.ParseIP(host) == nil || port == "" {
			// 閘道的 validated 模式只認 IP，主機名一律被擋（回 503）
			add("instances[%d].address %q 要是 ip:port", i, in.Address)
		}
		if seen[in.Address] {
			add("instances[%d].address %q 重複", i, in.Address)
		}
		seen[in.Address] = true
		switch in.Kind {
		case Generative:
			gen++
		case Small:
		default:
			add("instances[%d].kind %q 只能是 generative 或 small", i, in.Kind)
		}
		if in.Host == "" {
			add("instances[%d].host 不能是空的", i)
		}
		if in.GPU < 0 {
			add("instances[%d].gpu 不能是負數", i)
		}
	}
	if gen == 0 {
		add("instances 至少要有一個 generative")
	}
	for name, v := range map[string]int{"gateway.service_port": c.Gateway.ServicePort, "gateway.bind_port": c.Gateway.BindPort} {
		if v < 1 || v > 65535 {
			add("%s 要在 1 到 65535 之間", name)
		}
	}
	return errors.Join(errs...)
}
