// Package picker 保存各 vLLM 實例的負載，替每筆請求選一個生成式實例。
//
// 狀態只由兩處寫入：輪詢（Poll）寫指標與健康，Pick 寫「上次輪詢後自己送出的筆數」。
// 評分出錯、panic、沒有可評分的實例時，退回在設定的生成式實例間輪流選（fallback）。
// 例外是「全部摘除」：每個生成式實例都曾輪詢成功、現在都因連續失敗被摘除，且這個判斷
// 是新的（輪詢迴圈沒停）。這時預設拒收（Decision.Rejected），由 ext_proc 回 503；
// 設定 fallback.when_all_removed: round_robin 時照舊輪流送。只有行程停掉時閘道才會回 500。
package picker

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/config"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/metrics"
)

// 退路的原因，寫進 span 的 endpoint_picker.fallback_reason。
const (
	ReasonNoHealthy = "no_healthy_instance" // 全部摘除、從未輪詢成功或指標過期（全部摘除且拒收時也記這個）
	ReasonPanic     = "panic"
	ReasonBadScore  = "invalid_score"
)

type instance struct {
	cfg      config.Instance
	running  float64
	waiting  float64
	kv       float64
	sent     float64 // 上次輪詢成功後自己送出的筆數
	failures int     // 連續輪詢失敗次數
	healthy  bool    // 輪詢成功過，且連續失敗未達門檻
	lastOK   time.Time
	lastPoll time.Time // 最後一次輪詢（成功或失敗）有結果的時間
	lastErr  string
}

// Candidate 是一個生成式實例在這次決策的分數。
type Candidate struct {
	Address string
	Score   float64
}

// Decision 是一次選擇的結果。
type Decision struct {
	Endpoint       string
	Candidates     []Candidate // 只有走評分時才有
	SessionPresent bool
	Sticky         bool // 選中的是會話的偏好實例
	Fallback       bool
	FallbackReason string
	// Rejected：全部摘除且設定為 reject，不轉發；Endpoint 是空的，FallbackReason 照記。
	Rejected bool
}

// Picker 是 picker 的狀態。可被多條 ext_proc stream 同時呼叫。
type Picker struct {
	cfg    config.Config
	client *http.Client
	log    *slog.Logger
	now    func() time.Time

	mu   sync.Mutex
	all  []*instance // 照設定順序；同分時取順序在前的
	gens []*instance
	rr   uint64
	shed map[string]uint64 // 各優先序被丟的筆數
	// rejected 是因全部摘除而拒收的筆數；rejecting 記目前是否在拒收，log 只在切換時寫
	rejected  uint64
	rejecting bool

	// scoreHook 只給測試用：在評分前呼叫，可用來製造 panic。
	scoreHook func()
}

// New 建立 Picker。實例在第一次輪詢成功前不參與評分（Pick 走退路）。
func New(cfg config.Config, log *slog.Logger) *Picker {
	p := &Picker{
		cfg:    cfg,
		client: &http.Client{Timeout: cfg.Poll.Timeout},
		log:    log,
		now:    time.Now,
		shed:   map[string]uint64{},
	}
	for _, c := range cfg.Instances {
		in := &instance{cfg: c}
		p.all = append(p.all, in)
		if c.Kind == config.Generative {
			p.gens = append(p.gens, in)
		}
	}
	return p
}

// Run 每 poll.interval 輪詢一次，直到 ctx 結束。
func (p *Picker) Run(ctx context.Context, onRound func()) {
	t := time.NewTicker(p.cfg.Poll.Interval)
	defer t.Stop()
	for {
		p.safePoll(ctx)
		if onRound != nil {
			onRound()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// safePoll 包住 Poll 的 panic：輪詢迴圈不能停，停了指標會過期、全部走退路。
func (p *Picker) safePoll(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			p.log.Error("輪詢時 panic，這一輪略過", "panic", r)
		}
	}()
	p.Poll(ctx)
}

// Poll 同時抓所有實例的 /metrics 一次，更新狀態。
func (p *Picker) Poll(ctx context.Context) {
	p.mu.Lock()
	sentAtStart := make([]float64, len(p.all))
	for i, in := range p.all {
		sentAtStart[i] = in.sent
	}
	p.mu.Unlock()

	type result struct {
		vals map[string]float64
		err  error
	}
	results := make([]result, len(p.all))
	var wg sync.WaitGroup
	for i, in := range p.all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// 這裡 panic 會讓整個行程停掉（閘道回 500），改算這次輪詢失敗
			defer func() {
				if r := recover(); r != nil {
					results[i] = result{nil, fmt.Errorf("輪詢時 panic：%v", r)}
				}
			}()
			v, err := p.fetch(ctx, in.cfg)
			results[i] = result{v, err}
		}()
	}
	wg.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	m := p.cfg.Metrics
	for i, in := range p.all {
		r := results[i]
		in.lastPoll = now
		if r.err == nil {
			if !in.healthy && in.lastOK.IsZero() {
				p.log.Info("實例加入", "instance", in.cfg.Address)
			} else if !in.healthy {
				p.log.Info("實例恢復，加回", "instance", in.cfg.Address)
			}
			in.running = r.vals[m.Running]
			in.waiting = r.vals[m.Waiting]
			in.kv = r.vals[m.KVCache]
			// 只扣掉輪詢開始前送出的；輪詢期間送出的還沒反映在這次的指標裡
			in.sent = math.Max(0, in.sent-sentAtStart[i])
			in.failures = 0
			in.healthy = true
			in.lastOK = now
			in.lastErr = ""
			continue
		}
		in.failures++
		in.lastErr = r.err.Error()
		p.log.Error("輪詢失敗", "instance", in.cfg.Address, "failures", in.failures, "err", r.err)
		if in.healthy && in.failures >= p.cfg.Poll.FailureThreshold {
			in.healthy = false
			p.log.Error("連續輪詢失敗，摘除", "instance", in.cfg.Address, "failures", in.failures)
		}
	}
}

func (p *Picker) fetch(ctx context.Context, in config.Instance) (map[string]float64, error) {
	ctx, cancel := context.WithTimeout(ctx, p.cfg.Poll.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+in.Address+p.cfg.Poll.Path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("/metrics 回 HTTP %d", resp.StatusCode)
	}
	m := p.cfg.Metrics
	var kv []string
	if in.Kind == config.Generative {
		kv = []string{m.KVCache}
	}
	return metrics.Read(io.LimitReader(resp.Body, 8<<20), []string{m.Running, m.Waiting}, kv)
}

// usable 判斷實例的指標能不能用：健康，且最後一次成功沒有過期。
// 輪詢迴圈卡住時，lastOK 會停在過去，這裡把它當成不能用。
func (p *Picker) usable(in *instance, now time.Time) bool {
	if !in.healthy {
		return false
	}
	return now.Sub(in.lastOK) <= p.maxAge()
}

// maxAge 是指標還算新的期限：超過就當成輪詢迴圈停了。
func (p *Picker) maxAge() time.Duration {
	return time.Duration(p.cfg.Poll.FailureThreshold)*p.cfg.Poll.Interval + p.cfg.Poll.Timeout
}

// allRemoved 回傳是否每個生成式實例都曾輪詢成功、現在都已摘除，且摘除的判斷是新的。
// 從未輪詢成功（起動後第一輪之前）或輪詢迴圈停了（指標過期）都不算：那是 picker 不知道，
// 不是實例掛了。
func (p *Picker) allRemoved(now time.Time) bool {
	for _, in := range p.gens {
		if in.healthy || in.lastOK.IsZero() || now.Sub(in.lastPoll) > p.maxAge() {
			return false
		}
	}
	return len(p.gens) > 0
}

func (p *Picker) load(in *instance) float64 {
	s := p.cfg.Scoring
	return in.running*s.RunningWeight + in.waiting*s.WaitingWeight
}

func (p *Picker) cost(in *instance) float64 {
	if in.cfg.Kind == config.Generative {
		return p.cfg.Scoring.Cost.Generative
	}
	return p.cfg.Scoring.Cost.Small
}

// score 是單子定的公式：
// 自己的（執行中×權重 + 排隊×權重 + 已送出×權重）× 成本係數
// + Σ 同卡其他實例的（執行中×權重 + 排隊×權重）× 各自成本係數 × 鄰居權重
// + KV cache 超過門檻的加罰。被摘除的鄰居不計。
func (p *Picker) score(in *instance, now time.Time) float64 {
	s := p.cfg.Scoring
	v := (p.load(in) + in.sent*s.SentWeight) * p.cost(in)
	card := in.cfg.Card()
	for _, nb := range p.all {
		if nb == in || nb.cfg.Card() != card || !p.usable(nb, now) {
			continue
		}
		v += p.load(nb) * p.cost(nb) * s.NeighborWeight
	}
	if in.kv > s.KVCacheThreshold {
		v += s.KVCachePenalty
	}
	return v
}

// rendezvous 是一致性雜湊（最高隨機權重）：每個實例算 hash(session, 位址)，取最大。
// 摘除一個實例時，只有原本落在它上面的會話換實例。
func rendezvous(session string, ins []*instance) *instance {
	var best *instance
	var bestH uint64
	for _, in := range ins {
		h := fnv.New64a()
		_, _ = h.Write([]byte(session))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(in.cfg.Address))
		if v := h.Sum64(); best == nil || v > bestH {
			best, bestH = in, v
		}
	}
	return best
}

// Pick 替一筆請求選實例。session 是會話標頭的值，沒有就給空字串。
// 除了全部摘除且設定為 reject（回 Rejected、位址空的）之外，一定回一個位址。
func (p *Picker) Pick(session string) (d Decision) {
	defer func() {
		if r := recover(); r != nil {
			p.log.Error("評分 panic，走退路", "panic", r)
			d = p.Fallback(session, ReasonPanic)
		}
	}()
	d, reason := p.pickScored(session)
	if reason != "" {
		return p.Fallback(session, reason)
	}
	return d
}

func (p *Picker) pickScored(session string) (Decision, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.scoreHook != nil {
		p.scoreHook()
	}
	now := p.now()
	d := Decision{SessionPresent: session != ""}
	var eligible []*instance
	scores := map[*instance]float64{}
	var best *instance
	for _, in := range p.gens {
		if !p.usable(in, now) {
			continue
		}
		sc := p.score(in, now)
		if math.IsNaN(sc) || math.IsInf(sc, 0) {
			return Decision{}, ReasonBadScore
		}
		eligible = append(eligible, in)
		scores[in] = sc
		d.Candidates = append(d.Candidates, Candidate{in.cfg.Address, sc})
		if best == nil || sc < scores[best] {
			best = in
		}
	}
	if best == nil {
		if p.cfg.Fallback.WhenAllRemoved == config.Reject && p.allRemoved(now) {
			p.rejected++
			if !p.rejecting {
				p.rejecting = true
				p.log.Warn("生成式實例全部摘除，開始拒收（回 503）", "instances", len(p.gens))
			}
			return Decision{SessionPresent: d.SessionPresent, Rejected: true, FallbackReason: ReasonNoHealthy}, ""
		}
		p.stopRejecting("改走退路")
		return Decision{}, ReasonNoHealthy
	}
	p.stopRejecting("有實例可評分")
	chosen := best
	if session != "" {
		if pref := rendezvous(session, eligible); scores[pref] <= scores[best]+p.cfg.Session.Tolerance {
			chosen = pref
			d.Sticky = true
		}
	}
	chosen.sent++
	d.Endpoint = chosen.cfg.Address
	return d, ""
}

// Fallback 在設定的生成式實例間輪流選，不看健康與指標。
func (p *Picker) Fallback(session string, reason string) Decision {
	p.mu.Lock()
	defer p.mu.Unlock()
	in := p.gens[p.rr%uint64(len(p.gens))]
	p.rr++
	in.sent++
	p.log.Warn("走退路", "reason", reason, "instance", in.cfg.Address)
	return Decision{
		Endpoint:       in.cfg.Address,
		SessionPresent: session != "",
		Fallback:       true,
		FallbackReason: reason,
	}
}

// 優先序，見 config。
const (
	Critical  = config.Critical
	Standard  = config.Standard
	Sheddable = config.Sheddable
)

// ValidPriority 見 config.ValidPriority。
func ValidPriority(v string) bool { return config.ValidPriority(v) }

// Admission 是一筆請求要不要收的判斷。
type Admission struct {
	Priority  string
	Saturated bool // 判斷當下整組實例飽和
	Shed      bool // 要回 429，不轉發
}

// full 回傳實例有沒有達到任一個設定的門檻。
func (p *Picker) full(in *instance) bool {
	s := p.cfg.Shedding
	if s.WaitingThreshold != nil && in.waiting >= *s.WaitingThreshold {
		return true
	}
	if s.KVCacheThreshold != nil && in.kv >= *s.KVCacheThreshold {
		return true
	}
	return false
}

// saturated：所有能用的生成式實例都達到門檻才算飽和。
// 沒設門檻、或一個能用的實例都沒有（讀不到指標，狀況未知）都不算飽和，照收。
func (p *Picker) saturated(now time.Time) bool {
	if !p.cfg.Shedding.Enabled() {
		return false
	}
	n := 0
	for _, in := range p.gens {
		if !p.usable(in, now) {
			continue
		}
		if !p.full(in) {
			return false
		}
		n++
	}
	return n > 0
}

// Admit 判斷優先序 priority（三級之一）的請求要不要收。只有飽和時的 sheddable 不收。
// 出錯（panic）時照收：寧可多排隊，不把該收的請求丟掉。
func (p *Picker) Admit(priority string) (a Admission) {
	a.Priority = priority
	defer func() {
		if r := recover(); r != nil {
			p.log.Error("判斷飽和時 panic，照收", "panic", r)
			a = Admission{Priority: priority}
		}
	}()
	p.mu.Lock()
	defer p.mu.Unlock()
	a.Saturated = p.saturated(p.now())
	if a.Saturated && priority == config.Sheddable {
		a.Shed = true
		p.shed[priority]++
	}
	return a
}

// Saturated 回傳目前整組實例是否飽和。
func (p *Picker) Saturated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.saturated(p.now())
}

// ShedCounts 回傳各優先序被丟的筆數（三級都有鍵）。
func (p *Picker) ShedCounts() map[string]uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]uint64, len(config.Priorities))
	for _, pr := range config.Priorities {
		out[pr] = p.shed[pr]
	}
	return out
}

// stopRejecting 在拒收中時寫一行 log 並結束拒收狀態。呼叫端要持有 p.mu。
func (p *Picker) stopRejecting(why string) {
	if p.rejecting {
		p.rejecting = false
		p.log.Info("停止拒收", "reason", why)
	}
}

// RejectedCount 回傳因全部摘除而拒收的筆數（行程啟動後累計）。
func (p *Picker) RejectedCount() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rejected
}

// InstanceStatus 是 /status 回的一個實例。
type InstanceStatus struct {
	Address  string  `json:"address"`
	Kind     string  `json:"kind"`
	Card     string  `json:"card"`
	Healthy  bool    `json:"healthy"`
	Usable   bool    `json:"usable"`
	Failures int     `json:"failures"`
	Running  float64 `json:"running"`
	Waiting  float64 `json:"waiting"`
	KVCache  float64 `json:"kv_cache"`
	Sent     float64 `json:"sent_since_poll"`
	Score    float64 `json:"score,omitempty"`
	Full     bool    `json:"full"` // 達到 shedding 的任一個門檻
	LastOK   string  `json:"last_ok,omitempty"`
	LastErr  string  `json:"last_error,omitempty"`
}

// Status 回傳每個實例目前的狀態，照設定順序。
func (p *Picker) Status() []InstanceStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	out := make([]InstanceStatus, 0, len(p.all))
	for _, in := range p.all {
		st := InstanceStatus{
			Address: in.cfg.Address, Kind: string(in.cfg.Kind), Card: in.cfg.Card(),
			Healthy: in.healthy, Usable: p.usable(in, now), Failures: in.failures,
			Running: in.running, Waiting: in.waiting, KVCache: in.kv, Sent: in.sent,
			LastErr: in.lastErr, Full: in.cfg.Kind == config.Generative && p.full(in),
		}
		if !in.lastOK.IsZero() {
			st.LastOK = in.lastOK.UTC().Format(time.RFC3339Nano)
		}
		if in.cfg.Kind == config.Generative && st.Usable {
			st.Score = p.score(in, now)
		}
		out = append(out, st)
	}
	return out
}

// AnyUsable 回傳是否至少有一個生成式實例能走評分。
func (p *Picker) AnyUsable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for _, in := range p.gens {
		if p.usable(in, now) {
			return true
		}
	}
	return false
}
