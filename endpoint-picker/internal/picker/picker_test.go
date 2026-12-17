package picker

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/config"
	"github.com/is7and22/infra-kit/endpoint-picker/internal/fakevllm"
)

// 擺法照單子：三台主機，GPU 0 只跑生成式（8000），GPU 1 跑生成式（8001）與三個小模型。
// 名稱 <主機>-<角色>，例 h2-gen0 是第二台的專用卡。
var roles = []struct {
	role string
	kind config.Kind
	gpu  int
}{
	{"gen0", config.Generative, 0},
	{"gen1", config.Generative, 1},
	{"emb", config.Small, 1},
	{"rerank", config.Small, 1},
	{"enc", config.Small, 1},
}

type testCluster struct {
	p     *Picker
	fakes map[string]*fakevllm.Server
	srvs  map[string]*httptest.Server
	addr  map[string]string // 名稱 → 位址
	name  map[string]string // 位址 → 名稱
	logs  *bytes.Buffer
}

func newCluster(t *testing.T, mod func(*config.Config)) *testCluster {
	t.Helper()
	tc := &testCluster{
		fakes: map[string]*fakevllm.Server{}, srvs: map[string]*httptest.Server{},
		addr: map[string]string{}, name: map[string]string{}, logs: &bytes.Buffer{},
	}
	cfg := config.Default()
	cfg.Poll.Timeout = 500 * time.Millisecond
	for _, h := range []string{"h1", "h2", "h3"} {
		for _, r := range roles {
			n := h + "-" + r.role
			f := fakevllm.New(n, 1, 0)
			s := httptest.NewServer(f)
			t.Cleanup(s.Close)
			a := strings.TrimPrefix(s.URL, "http://")
			tc.fakes[n], tc.srvs[n], tc.addr[n], tc.name[a] = f, s, a, n
			cfg.Instances = append(cfg.Instances, config.Instance{Address: a, Kind: r.kind, Host: h, GPU: r.gpu})
		}
	}
	if mod != nil {
		mod(&cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	tc.p = New(cfg, slog.New(slog.NewTextHandler(tc.logs, nil)))
	return tc
}

func (tc *testCluster) set(names map[string]fakevllm.Metrics) {
	for n, m := range names {
		tc.fakes[n].Set(m)
	}
}

func (tc *testCluster) poll() { tc.p.Poll(context.Background()) }

func (tc *testCluster) pick(t *testing.T, session string) (string, Decision) {
	t.Helper()
	d := tc.p.Pick(session)
	n, ok := tc.name[d.Endpoint]
	if !ok {
		t.Fatalf("選到不認得的位址 %q", d.Endpoint)
	}
	return n, d
}

// 驗收 1 的情境：專用卡只有 1 筆執行中；共用卡的生成式閒著，但三個小模型很忙。
func busyNeighbors() map[string]fakevllm.Metrics {
	m := map[string]fakevllm.Metrics{}
	for _, h := range []string{"h1", "h2", "h3"} {
		m[h+"-gen0"] = fakevllm.Metrics{Running: 1}
		m[h+"-gen1"] = fakevllm.Metrics{}
		for _, r := range []string{"emb", "rerank", "enc"} {
			m[h+"-"+r] = fakevllm.Metrics{Running: 20, Waiting: 10}
		}
	}
	// 第二台的專用卡最閒，用來確認選的不是單純設定順序的第一個
	m["h2-gen0"] = fakevllm.Metrics{Running: 0.5}
	return m
}

// 驗收 1：專用卡閒、共用卡的小模型很忙時選專用卡。鄰居權重設 0 時這支要紅。
func TestBusyNeighborsSendToDedicatedCard(t *testing.T) {
	tc := newCluster(t, nil)
	tc.set(busyNeighbors())
	tc.poll()
	got, d := tc.pick(t, "")
	if got != "h2-gen0" {
		t.Fatalf("選了 %s，預期 h2-gen0；分數 %v", got, d.Candidates)
	}
	if d.Fallback {
		t.Fatalf("不該走退路：%s", d.FallbackReason)
	}
	// 共用卡：自己 0 + 三個鄰居各 (20×1 + 10×2)×0.1 = 12
	for _, c := range d.Candidates {
		if tc.name[c.Address] == "h1-gen1" && c.Score != 12 {
			t.Fatalf("h1-gen1 分數 %v，預期 12", c.Score)
		}
	}
}

// 對照：鄰居權重 0 時同一個情境會選共用卡，證明上一支測的是鄰居那一項。
func TestNeighborWeightZeroIgnoresSharedCardLoad(t *testing.T) {
	tc := newCluster(t, func(c *config.Config) { c.Scoring.NeighborWeight = 0 })
	tc.set(busyNeighbors())
	tc.poll()
	if got, _ := tc.pick(t, ""); !strings.HasSuffix(got, "-gen1") {
		t.Fatalf("鄰居權重 0 時選了 %s，預期共用卡的生成式", got)
	}
}

// 驗收 2：輪詢間隔內連送 5 筆，不全部落在同一個實例。拿掉「自己送出的筆數」時這支要紅。
func TestBurstWithinPollIntervalSpreads(t *testing.T) {
	tc := newCluster(t, nil)
	tc.poll() // 全部指標 0
	seen := map[string]int{}
	for i := 0; i < 5; i++ {
		got, _ := tc.pick(t, "")
		seen[got]++
	}
	if len(seen) < 2 {
		t.Fatalf("5 筆全部落在 %v", seen)
	}
}

func TestSentWeightZeroSendsBurstToOneInstance(t *testing.T) {
	tc := newCluster(t, func(c *config.Config) { c.Scoring.SentWeight = 0 })
	tc.poll()
	seen := map[string]int{}
	for i := 0; i < 5; i++ {
		got, _ := tc.pick(t, "")
		seen[got]++
	}
	if len(seen) != 1 {
		t.Fatalf("送出筆數權重 0 時預期全部同一個，實際 %v", seen)
	}
}

func TestSentCounterResetsOnPoll(t *testing.T) {
	tc := newCluster(t, nil)
	tc.poll()
	first, _ := tc.pick(t, "")
	tc.poll() // 指標沒變；送出的筆數歸零
	if again, _ := tc.pick(t, ""); again != first {
		t.Fatalf("輪詢後送出筆數應歸零，再選應回到 %s，實際 %s", first, again)
	}
}

// sessionPreferring 找一個偏好實例不是設定順序第一個生成式的 session。
func sessionPreferring(t *testing.T, tc *testCluster) (string, string) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		s := fmt.Sprintf("session-%d", i)
		if pref := rendezvous(s, tc.p.gens); tc.name[pref.cfg.Address] != "h1-gen0" {
			return s, tc.name[pref.cfg.Address]
		}
	}
	t.Fatal("找不到 session")
	return "", ""
}

// 驗收 3：分數差 ≤ 3 時連續選偏好實例；差 > 3 時改選最低分。
func TestSessionStickyWithinTolerance(t *testing.T) {
	tc := newCluster(t, nil)
	s, pref := sessionPreferring(t, tc)
	tc.set(map[string]fakevllm.Metrics{pref: {Running: 3}}) // 比最低分（0）高 3
	for i := 0; i < 3; i++ {
		tc.poll()
		got, d := tc.pick(t, s)
		if got != pref || !d.Sticky {
			t.Fatalf("第 %d 次：差 3 時應選偏好實例 %s，實際 %s（sticky=%v）", i+1, pref, got, d.Sticky)
		}
	}
}

func TestSessionLeavesPreferredBeyondTolerance(t *testing.T) {
	tc := newCluster(t, nil)
	s, pref := sessionPreferring(t, tc)
	tc.set(map[string]fakevllm.Metrics{pref: {Running: 3.5}}) // 比最低分高 3.5
	tc.poll()
	got, d := tc.pick(t, s)
	if got != "h1-gen0" || d.Sticky {
		t.Fatalf("差 3.5 時應選最低分 h1-gen0，實際 %s（sticky=%v）", got, d.Sticky)
	}
}

// 一致性雜湊：摘除一個實例，只有原本落在它上面的會話換實例。
func TestRendezvousRemapsOnlyRemovedInstance(t *testing.T) {
	tc := newCluster(t, nil)
	all := tc.p.gens
	removed := all[2]
	var rest []*instance
	for _, in := range all {
		if in != removed {
			rest = append(rest, in)
		}
	}
	moved := 0
	for i := 0; i < 2000; i++ {
		s := fmt.Sprintf("s%d", i)
		before, after := rendezvous(s, all), rendezvous(s, rest)
		if before != removed && before != after {
			t.Fatalf("session %s 原本在 %s，摘除別的實例後換到 %s", s, before.cfg.Address, after.cfg.Address)
		}
		if before == removed {
			moved++
		}
	}
	if moved == 0 {
		t.Fatal("沒有任何會話落在被摘除的實例，測試沒測到東西")
	}
}

// 驗收 4：連續 3 次輪詢失敗後不再被選，恢復後加回。
// 會話的偏好實例被摘除後，Pick 不能再選它：偏好實例只在可評分的實例中算。
// 若在全部生成式實例中算，被摘除的偏好實例沒有分數（當成 0），會一直被選中。
func TestSessionMovesOffRemovedPreferred(t *testing.T) {
	tc := newCluster(t, nil)
	s, pref := sessionPreferring(t, tc)
	tc.poll()
	if got, d := tc.pick(t, s); got != pref || !d.Sticky {
		t.Fatalf("摘除前應選偏好實例 %s，實際 %s", pref, got)
	}
	tc.fakes[pref].Set(fakevllm.Metrics{Status: 500})
	for i := 0; i < 3; i++ {
		tc.poll()
	}
	for i := 0; i < 5; i++ {
		got, d := tc.pick(t, s)
		if got == pref {
			t.Fatalf("偏好實例 %s 已摘除仍被選", pref)
		}
		if d.Fallback {
			t.Fatal("還有健康實例，不該走退路")
		}
	}
}

// Poll 與多條 stream 的 Pick、Status 同時跑；配 go test -race 抓資料競爭。
func TestConcurrentPollAndPick(t *testing.T) {
	tc := newCluster(t, nil)
	tc.poll()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			tc.p.Poll(ctx)
		}
	}()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if d := tc.p.Pick(fmt.Sprintf("s-%d", i%7)); d.Endpoint == "" {
					t.Error("沒有回目的地")
					return
				}
				_ = tc.p.Status()
				_ = tc.p.AnyUsable()
			}
		}()
	}
	wg.Wait()
	cancel()
	<-done
}

func TestUnhealthyAfterThreeFailuresAndBack(t *testing.T) {
	tc := newCluster(t, nil)
	// 除了 h2-gen0 都有負載，h2-gen0 是最低分
	m := map[string]fakevllm.Metrics{}
	for n := range tc.fakes {
		m[n] = fakevllm.Metrics{Running: 1}
	}
	m["h2-gen0"] = fakevllm.Metrics{}
	tc.set(m)
	tc.poll()
	if got, _ := tc.pick(t, ""); got != "h2-gen0" {
		t.Fatalf("預期 h2-gen0，實際 %s", got)
	}
	tc.fakes["h2-gen0"].Set(fakevllm.Metrics{Status: 500})
	for i := 0; i < 3; i++ {
		tc.poll()
	}
	for i := 0; i < 5; i++ {
		if got, _ := tc.pick(t, ""); got == "h2-gen0" {
			t.Fatal("連續失敗後仍被選")
		}
	}
	tc.fakes["h2-gen0"].Set(fakevllm.Metrics{})
	tc.poll()
	if got, _ := tc.pick(t, ""); got != "h2-gen0" {
		t.Fatalf("恢復後應加回並被選，實際 %s", got)
	}
}

func TestTwoFailuresKeepInstance(t *testing.T) {
	tc := newCluster(t, nil)
	m := map[string]fakevllm.Metrics{}
	for n := range tc.fakes {
		m[n] = fakevllm.Metrics{Running: 1}
	}
	m["h2-gen0"] = fakevllm.Metrics{}
	tc.set(m)
	tc.poll()
	tc.fakes["h2-gen0"].Set(fakevllm.Metrics{Status: 500})
	tc.poll()
	tc.poll()
	if got, _ := tc.pick(t, ""); got != "h2-gen0" {
		t.Fatalf("只失敗 2 次不該摘除（沿用上次指標），實際選 %s", got)
	}
}

// 指標名稱讀不到（vLLM 改名）：記錯誤，算成失敗，連續 3 次就摘除。
func TestMissingMetricCountsAsFailure(t *testing.T) {
	tc := newCluster(t, nil)
	m := map[string]fakevllm.Metrics{}
	for n := range tc.fakes {
		m[n] = fakevllm.Metrics{Running: 1}
	}
	m["h2-gen0"] = fakevllm.Metrics{Omit: []string{"vllm:num_requests_running"}}
	tc.set(m)
	for i := 0; i < 3; i++ {
		tc.poll()
	}
	for i := 0; i < 5; i++ {
		if got, _ := tc.pick(t, ""); got == "h2-gen0" {
			t.Fatal("讀不到指標的實例不該被選（指標當成 0 時它會是最低分）")
		}
	}
	if !strings.Contains(tc.logs.String(), "沒有預期的指標：vllm:num_requests_running") {
		t.Fatalf("log 沒寫出缺哪個指標：\n%s", tc.logs.String())
	}
}

func TestKVCachePenalty(t *testing.T) {
	tc := newCluster(t, nil)
	tc.set(map[string]fakevllm.Metrics{"h1-gen0": {KVCache: 0.95}, "h2-gen0": {Running: 5}})
	tc.poll()
	_, d := tc.pick(t, "")
	for _, c := range d.Candidates {
		if n := tc.name[c.Address]; n == "h1-gen0" && c.Score != 6 {
			t.Fatalf("KV cache 0.95 應加罰 6，實際分數 %v", c.Score)
		}
	}
	if got := tc.name[d.Endpoint]; got == "h1-gen0" {
		t.Fatal("KV cache 超過門檻的實例不該被選")
	}
}

func TestTieBreakFollowsConfigOrder(t *testing.T) {
	tc := newCluster(t, nil)
	tc.poll()
	if got, _ := tc.pick(t, ""); got != "h1-gen0" {
		t.Fatalf("同分時應取設定順序第一個 h1-gen0，實際 %s", got)
	}
}

// 退路：以下三支在「拿掉退路」時要紅（Pick 回空位址或 panic）。

func assertFallback(t *testing.T, tc *testCluster, reason string) {
	t.Helper()
	got := map[string]bool{}
	for i := 0; i < 6; i++ {
		n, d := tc.pick(t, "") // 位址不認得或空的，pick 會 Fatal
		if !d.Fallback || d.FallbackReason != reason {
			t.Fatalf("預期走退路（%s），實際 fallback=%v reason=%q", reason, d.Fallback, d.FallbackReason)
		}
		if !strings.Contains(n, "-gen") {
			t.Fatalf("退路選了小模型 %s", n)
		}
		got[n] = true
	}
	if len(got) != 6 {
		t.Fatalf("退路應在 6 個生成式實例間輪流，實際 %v", got)
	}
}

func TestFallbackWhenScoringPanics(t *testing.T) {
	tc := newCluster(t, nil)
	tc.poll()
	tc.p.scoreHook = func() { panic("測試用的評分 panic") }
	assertFallback(t, tc, ReasonPanic)
}

func roundRobin(c *config.Config) { c.Fallback.WhenAllRemoved = config.RoundRobin }

// 全部摘除時設 round_robin：舊行為，照輪流送。
func TestFallbackWhenAllMetricsFail(t *testing.T) {
	tc := newCluster(t, roundRobin)
	tc.poll()
	for _, f := range tc.fakes {
		f.Set(fakevllm.Metrics{Status: 500})
	}
	for i := 0; i < 3; i++ {
		tc.poll()
	}
	assertFallback(t, tc, ReasonNoHealthy)
}

func TestFallbackWhenAllInstancesRemoved(t *testing.T) {
	tc := newCluster(t, roundRobin)
	tc.poll()
	for _, s := range tc.srvs {
		s.Close() // 連線被拒
	}
	for i := 0; i < 3; i++ {
		tc.poll()
	}
	assertFallback(t, tc, ReasonNoHealthy)
}

func TestFallbackBeforeFirstPoll(t *testing.T) {
	tc := newCluster(t, nil)
	assertFallback(t, tc, ReasonNoHealthy)
}

// 輪詢迴圈卡住時，指標停在過去：當成過期，走退路。
func TestFallbackWhenMetricsStale(t *testing.T) {
	tc := newCluster(t, nil)
	tc.poll()
	tc.p.now = func() time.Time { return time.Now().Add(10 * time.Second) }
	assertFallback(t, tc, ReasonNoHealthy)
}

// 起動時就連不上的實例：從未輪詢成功，失敗再多次也不算「全部摘除」，照舊走退路。
// 條件寫成「沒有健康實例」時這支與 TestFallbackBeforeFirstPoll 會紅。
func TestFallbackWhenNeverPolledEvenAfterFailures(t *testing.T) {
	tc := newCluster(t, nil)
	for _, s := range tc.srvs {
		s.Close()
	}
	for i := 0; i < 5; i++ {
		tc.poll()
	}
	assertFallback(t, tc, ReasonNoHealthy)
	if n := tc.p.RejectedCount(); n != 0 {
		t.Fatalf("從未輪詢成功時不該拒收，拒收 %d 筆", n)
	}
}

// removeAll 讓全部實例先輪詢成功一次，再連續失敗到摘除。
func removeAll(tc *testCluster) {
	tc.poll()
	for _, f := range tc.fakes {
		f.Set(fakevllm.Metrics{Status: 500})
	}
	for i := 0; i < 3; i++ {
		tc.poll()
	}
}

func assertRejected(t *testing.T, tc *testCluster) {
	t.Helper()
	d := tc.p.Pick("s1")
	if !d.Rejected || d.Endpoint != "" || d.Fallback || d.FallbackReason != ReasonNoHealthy {
		t.Fatalf("預期拒收（位址空、原因 %s），實際 %+v", ReasonNoHealthy, d)
	}
}

// 預設：全部摘除時拒收，計數加 1，log 有一行。
func TestRejectWhenAllRemoved(t *testing.T) {
	tc := newCluster(t, nil)
	removeAll(tc)
	assertRejected(t, tc)
	assertRejected(t, tc)
	if n := tc.p.RejectedCount(); n != 2 {
		t.Fatalf("拒收計數應為 2，實際 %d", n)
	}
	if n := strings.Count(tc.logs.String(), "開始拒收"); n != 1 {
		t.Fatalf("拒收兩筆應只寫一行開始拒收，實際 %d 行：\n%s", n, tc.logs.String())
	}
}

// 恢復：任一生成式實例輪詢成功一次，就停止拒收、照評分選它。
func TestRejectStopsAfterOneRecovers(t *testing.T) {
	tc := newCluster(t, nil)
	removeAll(tc)
	assertRejected(t, tc)
	tc.fakes["h3-gen1"].Set(fakevllm.Metrics{})
	tc.poll()
	n, d := tc.pick(t, "")
	if d.Rejected || d.Fallback || n != "h3-gen1" {
		t.Fatalf("恢復一個後應照評分選 h3-gen1，實際 %s %+v", n, d)
	}
	if !strings.Contains(tc.logs.String(), "停止拒收") {
		t.Fatalf("恢復後 log 沒寫停止拒收：\n%s", tc.logs.String())
	}
}

// 只有一部分摘除時不拒收：照舊選健康的。
func TestPartialRemovalNotRejected(t *testing.T) {
	tc := newCluster(t, nil)
	tc.poll()
	for n, f := range tc.fakes {
		if n != "h2-gen1" {
			f.Set(fakevllm.Metrics{Status: 500})
		}
	}
	for i := 0; i < 3; i++ {
		tc.poll()
	}
	for i := 0; i < 5; i++ {
		n, d := tc.pick(t, "")
		if d.Rejected || d.Fallback || n != "h2-gen1" {
			t.Fatalf("只剩 h2-gen1 健康時應選它，實際 %s %+v", n, d)
		}
	}
}

// 有一個生成式實例從未輪詢成功、其餘都摘除：不算全部摘除，走退路。
func TestOneNeverPolledIsNotAllRemoved(t *testing.T) {
	tc := newCluster(t, nil)
	tc.srvs["h1-gen0"].Close()
	removeAll(tc)
	assertFallback(t, tc, ReasonNoHealthy)
}

// 全部摘除後輪詢迴圈停了（摘除的判斷過期）：picker 不知道現況，走退路、不拒收。
func TestStaleRemovalFallsBack(t *testing.T) {
	tc := newCluster(t, nil)
	removeAll(tc)
	assertRejected(t, tc)
	tc.p.now = func() time.Time { return time.Now().Add(10 * time.Second) }
	assertFallback(t, tc, ReasonNoHealthy)
}
