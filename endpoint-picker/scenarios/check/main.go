// check 對已經起好的情境環境送請求、讀 picker /status 與 sim /metrics，印量到的數字與判定。
// 由 ../run.sh 呼叫，環境的起與收由 run.sh 負責；一個實例掛掉情境會用 docker compose 停 sim
// （compose 的專案與檔案由 run.sh 經 COMPOSE_PROJECT_NAME、COMPOSE_FILE 給）。
//
// 結束碼：0 過、1 不過、2 環境錯（連不上、等不到就緒）、3 已知限制（斷線情境，結果照實印出）、
// 4 已知限制的結果改變了（斷線情境經閘道也中止，印出來請人更新 README）。
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var (
	gateway = flag.String("gateway", "http://127.0.0.1:18180", "閘道")
	status  = flag.String("status", "http://127.0.0.1:18193", "picker 狀態端點")
	simURL  = [2]*string{
		flag.String("sim-a", "http://127.0.0.1:18111", "sim-a 直連"),
		flag.String("sim-b", "http://127.0.0.1:18112", "sim-b 直連"),
	}
)

// envError 是環境問題（結束碼 2），不是判定不合。
type envError struct{ error }

// errChanged 表示已知限制的結果改變了（結束碼 4）。
var errChanged = errors.New("已知限制的結果改變")

func main() {
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "用法：check [旗標] <情境>")
		os.Exit(2)
	}
	name := flag.Arg(0)
	scenarios := map[string]func() ([]string, string, bool, error){
		"saturated":        wrap(saturated),
		"one-full":         wrap(oneFull),
		"slow":             wrap(slow),
		"error":            wrap(errorScenario),
		"instance-down":    wrap(instanceDown),
		"instance-down-rr": wrap(instanceDownRR),
		"priority-source":  wrap(prioritySource),
		"upstream-errors":  wrap(upstreamErrors),
		"mismatch":         wrap(mismatch),
		"gateway-timeout":  wrap(gatewayTimeout),
		"cut-off":          wrap(cutOff),
		"disconnect":       disconnect,
	}
	run, ok := scenarios[name]
	if !ok {
		fmt.Fprintln(os.Stderr, "沒有這個情境：", name)
		os.Exit(2)
	}
	problems, note, known, err := run()
	changed := errors.Is(err, errChanged)
	if changed {
		err = nil
	}
	if err != nil {
		fmt.Printf("  環境錯：%v\n", err)
		os.Exit(2)
	}
	if note != "" {
		fmt.Println("  " + note)
	}
	for _, p := range problems {
		fmt.Println("  不合：" + p)
	}
	switch {
	case len(problems) > 0:
		os.Exit(1)
	case changed:
		os.Exit(4)
	case known:
		os.Exit(3)
	}
}

func wrap(f func() ([]string, error)) func() ([]string, string, bool, error) {
	return func() ([]string, string, bool, error) {
		p, err := f()
		return p, "", false, err
	}
}

func logf(format string, a ...any) { fmt.Printf("  "+format+"\n", a...) }

// ---- 請求 ----

type req struct {
	base      string // 閘道或 sim 直連
	headers   map[string]string
	maxTokens int
	timeout   time.Duration
	path      string // 不給是 /v1/chat/completions
	body      string // 不給用 chatBody(maxTokens)
}

func chatBody(maxTokens int) string {
	return fmt.Sprintf(`{"model":"m","stream":true,"max_tokens":%d,"ignore_eos":true,"messages":[{"role":"user","content":"hi"}]}`, maxTokens)
}

func chat(r req) reply {
	if r.maxTokens == 0 {
		r.maxTokens = 5
	}
	if r.timeout == 0 {
		r.timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	if r.path == "" {
		r.path = "/v1/chat/completions"
	}
	if r.body == "" {
		r.body = chatBody(r.maxTokens)
	}
	hr, _ := http.NewRequestWithContext(ctx, http.MethodPost, r.base+r.path, strings.NewReader(r.body))
	hr.Header.Set("Content-Type", "application/json")
	for k, v := range r.headers {
		hr.Header.Set(k, v)
	}
	start := time.Now()
	out := reply{}
	resp, err := http.DefaultClient.Do(hr)
	if err == nil {
		out.Status = resp.StatusCode
		out.RetryAfter = resp.Header.Get("Retry-After")
		out.ContentType = resp.Header.Get("Content-Type")
		var b []byte
		b, err = io.ReadAll(resp.Body)
		resp.Body.Close()
		out.Body = string(b)
		out.Done = strings.Contains(out.Body, "data: [DONE]")
		if len(out.Body) > 300 {
			out.Body = out.Body[:300]
		}
	}
	out.Elapsed = time.Since(start)
	if err != nil {
		out.Err = err.Error()
		out.Timeout = errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	return out
}

// parallel 同時送出，照順序回傳結果。
func parallel(rs ...req) []reply {
	out := make([]reply, len(rs))
	var wg sync.WaitGroup
	for i, r := range rs {
		wg.Add(1)
		go func() { defer wg.Done(); out[i] = chat(r) }()
	}
	wg.Wait()
	return out
}

func prio(p string) map[string]string { return map[string]string{"x-inference-priority": p} }

// ---- 狀態 ----

type pickerStatus struct {
	Ready     bool              `json:"ready"`
	AnyScored bool              `json:"any_scored"`
	Saturated bool              `json:"saturated"`
	Shed      map[string]uint64 `json:"shed"`
	Rejected  uint64            `json:"rejected_all_removed"`
	Instances []struct {
		Address string  `json:"address"`
		Healthy bool    `json:"healthy"`
		Full    bool    `json:"full"`
		Running float64 `json:"running"`
		Waiting float64 `json:"waiting"`
	} `json:"instances"`
}

var simAddr = [2]string{"192.0.2.11:8000", "192.0.2.12:8000"}

func getStatus() (pickerStatus, error) {
	var s pickerStatus
	resp, err := http.Get(*status + "/status")
	if err != nil {
		return s, envError{err}
	}
	defer resp.Body.Close()
	return s, json.NewDecoder(resp.Body).Decode(&s)
}

// inst 回傳 sim i（0 是 a）在 /status 的那一筆。
func (s pickerStatus) inst(i int) (healthy, full bool) {
	for _, in := range s.Instances {
		if in.Address == simAddr[i] {
			return in.Healthy, in.Full
		}
	}
	return false, false
}

// waitStatus 每 100 ms 讀一次 /status，直到 cond 成立或逾時；回傳最後一次讀到的。
func waitStatus(limit time.Duration, cond func(pickerStatus) bool) (pickerStatus, bool, error) {
	deadline := time.Now().Add(limit)
	for {
		s, err := getStatus()
		if err != nil {
			return s, false, err
		}
		if cond(s) {
			return s, true, nil
		}
		if time.Now().After(deadline) {
			return s, false, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type simMetrics struct{ running, waiting, done float64 }

func readSim(i int) (simMetrics, error) {
	resp, err := http.Get(*simURL[i] + "/metrics")
	if err != nil {
		return simMetrics{}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	t := string(b)
	var m simMetrics
	var ok1, ok2, ok3 bool
	m.running, ok1 = metricSum(t, "vllm:num_requests_running")
	m.waiting, ok2 = metricSum(t, "vllm:num_requests_waiting")
	m.done, ok3 = metricSum(t, "vllm:request_success_total")
	if !ok1 || !ok2 {
		return m, envError{fmt.Errorf("sim-%c /metrics 沒有 running 或 waiting 指標", 'a'+i)}
	}
	if !ok3 {
		m.done = 0 // 還沒有請求完成過時不輸出
	}
	return m, nil
}

func readSims() ([2]simMetrics, error) {
	var out [2]simMetrics
	for i := range out {
		m, err := readSim(i)
		if err != nil {
			return out, envError{err}
		}
		out[i] = m
	}
	return out, nil
}

// waitIdle 等兩個 sim 都沒有執行中、排隊中的請求。
func waitIdle(limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		ms, err := readSims()
		if err != nil {
			return err
		}
		if ms[0].running+ms[0].waiting+ms[1].running+ms[1].waiting == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return envError{fmt.Errorf("%s 內 sim 沒閒下來", limit)}
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ---- 情境 ----

// fill 經閘道送 n 筆 standard 墊負載，不等結果；回傳等它們做完的函式。
func fill(base string, n int) func() []reply {
	ch := make(chan []reply, 1)
	go func() {
		rs := make([]req, n)
		for i := range rs {
			rs[i] = req{base: base}
		}
		ch <- parallel(rs...)
	}()
	return func() []reply { return <-ch }
}

// saturate 墊滿兩個 sim，等到 picker 判飽和且兩個 sim 的排隊數都到 1。
func saturate() (saturation, func() []reply, error) {
	wait := fill(*gateway, 6) // 一次只跑 1 筆，每個 sim 約 3 筆：1 筆執行、2 筆排隊
	var pre saturation
	s, _, err := waitStatus(8*time.Second, func(s pickerStatus) bool { return s.Saturated })
	if err != nil {
		return pre, wait, err
	}
	ms, err := readSims()
	if err != nil {
		return pre, wait, err
	}
	pre = saturation{Saturated: s.Saturated, Waiting: [2]float64{ms[0].waiting, ms[1].waiting}}
	logf("送判定請求前：picker saturated=%v；sim-a running=%.0f waiting=%.0f；sim-b running=%.0f waiting=%.0f",
		s.Saturated, ms[0].running, ms[0].waiting, ms[1].running, ms[1].waiting)
	return pre, wait, nil
}

func saturated() ([]string, error) {
	pre, wait, err := saturate()
	if err != nil {
		return nil, err
	}
	rs := parallel(
		req{base: *gateway, headers: prio("sheddable")},
		req{base: *gateway, headers: prio("critical")},
		req{base: *gateway, headers: prio("standard")},
	)
	wait()
	o := saturatedObs{Pre: pre, Sheddable: rs[0], Critical: rs[1], Standard: rs[2]}
	logf("sheddable：%s", o.Sheddable)
	logf("critical：%s", o.Critical)
	logf("standard：%s", o.Standard)
	return judgeSaturated(o), nil
}

func prioritySource() ([]string, error) {
	pre, wait, err := saturate()
	if err != nil {
		return nil, err
	}
	rs := parallel(
		req{base: *gateway, headers: map[string]string{"x-caller": "batch-job"}},
		req{base: *gateway, headers: map[string]string{"x-caller": "batch-job", "x-inference-priority": "critical"}},
		req{base: *gateway},
	)
	wait()
	o := priorityObs{Pre: pre, SourceOnly: rs[0], SourceCritical: rs[1], Plain: rs[2]}
	logf("x-caller: batch-job：%s", o.SourceOnly)
	logf("x-caller: batch-job + critical：%s", o.SourceCritical)
	logf("不帶標頭：%s", o.Plain)
	return judgePriority(o), nil
}

func oneFull() ([]string, error) {
	// 直連 sim-a 墊 4 筆（1 筆執行、3 筆排隊）：分數 1+3×2=7，閒的 sim-b 在一個輪詢間隔內收到 7 筆前都比它低
	const fills, n = 4, 10
	wait := fill(*simURL[0], fills)
	s, _, err := waitStatus(8*time.Second, func(s pickerStatus) bool { _, f := s.inst(0); return f })
	if err != nil {
		return nil, err
	}
	before, err := readSims()
	if err != nil {
		return nil, err
	}
	o := oneFullObs{Saturated: s.Saturated}
	_, o.AFull = s.inst(0)
	_, o.BFull = s.inst(1)
	logf("送請求前：sim-a full=%v、sim-b full=%v、saturated=%v；sim-a waiting=%.0f", o.AFull, o.BFull, o.Saturated, before[0].waiting)
	rs := make([]req, n)
	out := make([]reply, n)
	var wg sync.WaitGroup
	for i := range rs { // 每 250 ms 送一筆 sheddable，不等前一筆
		wg.Add(1)
		go func() { defer wg.Done(); out[i] = chat(req{base: *gateway, headers: prio("sheddable")}) }()
		time.Sleep(250 * time.Millisecond)
	}
	wg.Wait()
	wait()
	after, err := readSims()
	if err != nil {
		return nil, err
	}
	// sim-a 的完成數扣掉讀 before 時直連墊的還沒做完的筆數，剩下的是經閘道送來的
	o.Replies = out
	o.ToA = int(after[0].done-before[0].done) - int(before[0].running+before[0].waiting)
	o.ToB = int(after[1].done - before[1].done)
	ok := 0
	for _, r := range out {
		if r.completed() {
			ok++
		}
	}
	logf("送 %d 筆 sheddable：完成 %d；sim-a 收 %d、sim-b 收 %d", n, ok, o.ToA, o.ToB)
	return judgeOneFull(o), nil
}

func slow() ([]string, error) {
	const limit = 5 * time.Second
	r := chat(req{base: *gateway, timeout: limit})
	logf("呼叫端時限 %.0f 秒：%s", limit.Seconds(), r)
	return judgeSlow(slowObs{Limit: limit, Reply: r}), nil
}

func errorScenario() ([]string, error) {
	var o errorObs
	for range 3 {
		o.Standard = append(o.Standard, chat(req{base: *gateway}))
		o.Sheddable = append(o.Sheddable, chat(req{base: *gateway, headers: prio("sheddable")}))
	}
	// 等兩輪輪詢，讓 picker 看到送錯之後的指標
	time.Sleep(2200 * time.Millisecond)
	s, err := getStatus()
	if err != nil {
		return nil, err
	}
	ms, err := readSims()
	if err != nil {
		return nil, err
	}
	o.Saturated, o.ShedSheddable = s.Saturated, s.Shed["sheddable"]
	o.Waiting = [2]float64{ms[0].waiting, ms[1].waiting}
	for i, r := range append(append([]reply{}, o.Standard...), o.Sheddable...) {
		logf("第 %d 筆：%s body=%.80q", i+1, r, r.Body)
	}
	logf("之後：picker saturated=%v、shed.sheddable=%d；sim 排隊數 %.0f、%.0f", o.Saturated, o.ShedSheddable, o.Waiting[0], o.Waiting[1])
	return judgeError(o), nil
}

func compose(args ...string) error {
	out, err := exec.Command("docker", append([]string{"compose"}, args...)...).CombinedOutput()
	if err != nil {
		return envError{fmt.Errorf("docker compose %s：%v\n%s", strings.Join(args, " "), err, out)}
	}
	return nil
}

func instanceDown() ([]string, error) {
	var o downObs
	if err := compose("stop", "-t", "1", "sim-b"); err != nil {
		return nil, err
	}
	t0 := time.Now()
	_, ok, err := waitStatus(10*time.Second, func(s pickerStatus) bool { h, _ := s.inst(1); return !h })
	if err != nil {
		return nil, err
	}
	o.BUnhealthy = ok
	logf("停 sim-b 後 %.1f 秒 /status 顯示它不健康=%v", time.Since(t0).Seconds(), ok)
	before, err := readSim(0)
	if err != nil {
		return nil, err
	}
	for range 10 {
		o.Replies = append(o.Replies, chat(req{base: *gateway}))
	}
	after, err := readSim(0)
	if err != nil {
		return nil, err
	}
	o.ToA = int(after.done - before.done)
	ok2 := 0
	for _, r := range o.Replies {
		if r.completed() {
			ok2++
		}
	}
	logf("送 10 筆：完成 %d，sim-a 收 %d", ok2, o.ToA)

	if err := compose("stop", "-t", "1", "sim-a"); err != nil {
		return nil, err
	}
	s, ok, err := waitStatus(10*time.Second, func(s pickerStatus) bool { h, _ := s.inst(0); return !h })
	if err != nil {
		return nil, err
	}
	o.AUnhealthy, o.Saturated = ok, s.Saturated
	// 預設 fallback.when_all_removed: reject：picker 回 503，閘道不連上游。用戶端時限 5 秒，留給回歸成舊行為時看得出來
	o.Sheddable = chat(req{base: *gateway, headers: prio("sheddable"), timeout: 5 * time.Second})
	s2, err := getStatus()
	if err != nil {
		return nil, err
	}
	o.Rejected = s2.Rejected - s.Rejected
	logf("兩個都停：sim-a 不健康=%v、saturated=%v、any_scored=%v；sheddable：%s；拒收計數 +%d", ok, s.Saturated, s.AnyScored, o.Sheddable, o.Rejected)

	if err := compose("start", "sim-a"); err != nil {
		return nil, err
	}
	t1 := time.Now()
	_, ok, err = waitStatus(30*time.Second, func(s pickerStatus) bool { h, _ := s.inst(0); return h })
	if err != nil {
		return nil, err
	}
	o.ARecovered = ok
	o.AfterRecover = chat(req{base: *gateway, timeout: 10 * time.Second})
	logf("重啟 sim-a 後 %.1f 秒 /status 顯示它健康=%v；下一筆：%s", time.Since(t1).Seconds(), ok, o.AfterRecover)
	return judgeDown(o), nil
}

// instanceDownRR：同「一個實例掛掉」的環境，picker 設 fallback.when_all_removed: round_robin（舊行為）。
// 兩個都停、摘除後，退路照輪流送到已停的實例，閘道連不上、一直等到呼叫端時限。
func instanceDownRR() ([]string, error) {
	o := downRRObs{Limit: 5 * time.Second}
	if err := compose("stop", "-t", "1", "sim-a", "sim-b"); err != nil {
		return nil, err
	}
	s, ok, err := waitStatus(10*time.Second, func(s pickerStatus) bool {
		a, _ := s.inst(0)
		b, _ := s.inst(1)
		return !a && !b
	})
	if err != nil {
		return nil, err
	}
	o.Unhealthy = ok
	o.Reply = chat(req{base: *gateway, headers: prio("sheddable"), timeout: o.Limit})
	s2, err := getStatus()
	if err != nil {
		return nil, err
	}
	o.Rejected = s2.Rejected - s.Rejected
	logf("兩個都停：都不健康=%v；sheddable：%s；拒收計數 +%d", ok, o.Reply, o.Rejected)
	return judgeDownRR(o), nil
}

// disconnect：讀到第一塊就斷線，看 sim 多久不再執行這筆。先直連當對照，再經閘道。
func disconnect() ([]string, string, bool, error) {
	const tokens, itl = 100, 100 * time.Millisecond // 與 disconnect/sim-*.yaml 一致
	var o disconnectObs
	o.Generation = tokens * itl
	measure := func(base string) (time.Duration, error) {
		if err := waitIdle(15 * time.Second); err != nil {
			return 0, err
		}
		ctx, cancel := context.WithCancel(context.Background())
		hr, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", strings.NewReader(chatBody(tokens)))
		hr.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(hr)
		if err != nil {
			cancel()
			return 0, envError{err}
		}
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		if !strings.HasPrefix(line, "data:") {
			cancel()
			return 0, envError{fmt.Errorf("第一塊不是 SSE：%q", line)}
		}
		ms, err := readSims()
		if err != nil {
			cancel()
			return 0, err
		}
		if ms[0].running+ms[1].running == 0 {
			cancel()
			return 0, envError{errors.New("讀到第一塊時 sim 沒有執行中的請求")}
		}
		cancel() // 斷線
		resp.Body.Close()
		closed := time.Now()
		for time.Since(closed) < o.Generation+5*time.Second {
			ms, err := readSims()
			if err != nil {
				return 0, err
			}
			if ms[0].running+ms[1].running == 0 {
				return time.Since(closed), nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return -1, nil
	}
	var err error
	if o.DirectAbort, err = measure(*simURL[0]); err != nil {
		return nil, "", false, err
	}
	if o.GatewayAbort, err = measure(*gateway); err != nil {
		return nil, "", false, err
	}
	logf("整段生成約 %.0f 秒；直連斷線：%s；經閘道斷線：%s", o.Generation.Seconds(), fmtAbort(o.DirectAbort), fmtAbort(o.GatewayAbort))
	p, note, changed := judgeDisconnect(o)
	if changed {
		return p, note, false, errChanged
	}
	return p, note, true, nil
}

// simConfig 改兩個 sim 的設定（inference-sim v1.1.0 的 POST /admin/config）。
func simConfig(body string) error {
	for i := range simURL {
		resp, err := http.Post(*simURL[i]+"/admin/config", "application/json", strings.NewReader(body))
		if err != nil {
			return envError{err}
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return envError{fmt.Errorf("sim-%c /admin/config 回 %d", 'a'+i, resp.StatusCode)}
		}
	}
	return nil
}

func shedTotal(s pickerStatus) uint64 {
	var n uint64
	for _, v := range s.Shed {
		n += v
	}
	return n
}

// upstreamErrors：vLLM（sim）自己回的 4xx 經閘道原樣送回，跟 picker、閘道自己回的分得開。
func upstreamErrors() ([]string, error) {
	var o upstreamObs
	s0, err := getStatus()
	if err != nil {
		return nil, err
	}
	o.ShedBefore = shedTotal(s0)
	o.WrongModel = chat(req{base: *gateway, body: `{"model":"no-such-model","stream":true,"max_tokens":5,"messages":[{"role":"user","content":"hi"}]}`})
	long := strings.Repeat("word ", 5000) // sim 的模型長度預設 1024
	o.TooLong = chat(req{base: *gateway, body: `{"model":"m","stream":true,"max_tokens":5,"messages":[{"role":"user","content":"` + long + `"}]}`})
	if err := simConfig(`{"failure-injection-rate":100,"failure-types":["rate_limit"]}`); err != nil {
		return nil, err
	}
	o.RateLimit = chat(req{base: *gateway, headers: prio("sheddable")})
	if err := simConfig(`{"failure-injection-rate":100,"failure-types":["invalid_api_key"]}`); err != nil {
		return nil, err
	}
	o.BadKey = chat(req{base: *gateway})
	if err := simConfig(`{"failure-injection-rate":0}`); err != nil {
		return nil, err
	}
	o.NoRoute = chat(req{base: *gateway, path: "/v1/completions"})
	s1, err := getStatus()
	if err != nil {
		return nil, err
	}
	o.ShedAfter, o.RejectDelta = shedTotal(s1), s1.Rejected-s0.Rejected
	for _, c := range []struct {
		what string
		r    reply
	}{{"模型名稱錯", o.WrongModel}, {"提示太長", o.TooLong}, {"sim 注入 rate_limit", o.RateLimit}, {"sim 注入 invalid_api_key", o.BadKey}, {"閘道沒有的路徑", o.NoRoute}} {
		logf("%s：%s 分類「%s」body=%.100q", c.what, c.r, classify(c.r), c.r.Body)
	}
	return judgeUpstream(o), nil
}

// mismatch：閘道設定由 gateway-from.yaml 產出（只有 sim-b），picker 設定只有 sim-a。
// picker 選 sim-a，閘道的 workloads 裡沒有，回 503。
func mismatch() ([]string, error) {
	s0, err := getStatus()
	if err != nil {
		return nil, err
	}
	var o mismatchObs
	for range 3 {
		o.Replies = append(o.Replies, chat(req{base: *gateway, timeout: 5 * time.Second}))
	}
	s1, err := getStatus()
	if err != nil {
		return nil, err
	}
	o.PickerHealth = len(s1.Instances) > 0
	for _, in := range s1.Instances {
		o.PickerHealth = o.PickerHealth && in.Healthy
	}
	o.RejectDelta = s1.Rejected - s0.Rejected
	for i, r := range o.Replies {
		logf("第 %d 筆：%s 分類「%s」body=%q", i+1, r, classify(r), r.Body)
	}
	logf("picker /status：實例都健康=%v，拒收計數 +%d", o.PickerHealth, o.RejectDelta)
	return judgeMismatch(o), nil
}

// gatewayTimeout：兩個 sim 首字 30 秒，閘道 request_timeout 2 秒（gateway-timeout/picker.yaml）。
func gatewayTimeout() ([]string, error) {
	o := gwTimeoutObs{Timeout: 2 * time.Second}
	o.Reply = chat(req{base: *gateway, timeout: 10 * time.Second})
	logf("request_timeout %.0f 秒：%s 分類「%s」body=%q", o.Timeout.Seconds(), o.Reply, classify(o.Reply), o.Reply.Body)
	return judgeGWTimeout(o), nil
}

// cutOff：串流開始約 1 秒後把兩個 sim 都 kill 掉，看呼叫端拿到什麼。
func cutOff() ([]string, error) {
	o := cutOffObs{Limit: 15 * time.Second}
	ch := make(chan reply, 1)
	go func() { ch <- chat(req{base: *gateway, maxTokens: 100, timeout: o.Limit}) }() // 每字 100 ms，約 10 秒
	time.Sleep(time.Second)
	if err := compose("kill", "sim-a", "sim-b"); err != nil {
		return nil, err
	}
	o.Reply = <-ch
	logf("串流約 1 秒時上游被 kill：%s 分類「%s」讀 body 錯誤=%q", o.Reply, classify(o.Reply), o.Reply.Err)
	return judgeCutOff(o), nil
}
