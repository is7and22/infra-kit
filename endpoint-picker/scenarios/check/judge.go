package main

// 各情境的判定：輸入量到的數字，回傳不合的項目（空的就是過）。
// 只做判斷、不碰網路，judge_test.go 用改錯的觀測值確認每條判定會紅。

import (
	"bufio"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// simErrorBody 是 inference-sim v1.1.0 注入 server_error 時回的訊息，用來分辨 5xx 是 sim 回的、不是閘道自己回的。
const simErrorBody = "The server is overloaded or not ready yet."

// reply 是一筆經閘道或直連的請求結果。
type reply struct {
	Status     int
	RetryAfter string
	Done       bool // 串流收到 data: [DONE]
	Body       string
	Err        string // 用戶端錯誤（逾時、連線失敗）
	Timeout    bool   // 用戶端時限到
	Elapsed    time.Duration
}

func (r reply) String() string {
	if r.Err != "" {
		return fmt.Sprintf("錯誤 %q（%.1f 秒）", r.Err, r.Elapsed.Seconds())
	}
	s := fmt.Sprintf("%d", r.Status)
	if r.RetryAfter != "" {
		s += " Retry-After=" + r.RetryAfter
	}
	if r.Done {
		s += " 串流完成"
	}
	return fmt.Sprintf("%s（%.1f 秒）", s, r.Elapsed.Seconds())
}

func (r reply) completed() bool { return r.Err == "" && r.Status == 200 && r.Done }

func (r reply) shed() bool { return r.Err == "" && r.Status == 429 && r.RetryAfter != "" }

// metricSum 加總 Prometheus 文字格式裡名稱為 name 的所有樣本；找不到回 false。
func metricSum(text, name string) (float64, bool) {
	var sum float64
	found := false
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, name) {
			continue
		}
		rest := line[len(name):]
		if rest == "" || (rest[0] != '{' && rest[0] != ' ') {
			continue // 名稱只是前綴，例 vllm:num_requests_running_x
		}
		f := strings.Fields(rest[strings.LastIndex(rest, "}")+1:])
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			continue
		}
		sum += v
		found = true
	}
	return sum, found
}

// 全部飽和、優先序來源共用的前提：送要判斷的請求前，picker 判飽和且兩個 sim 真的有排隊。
type saturation struct {
	Saturated bool
	Waiting   [2]float64 // sim-a、sim-b 的 vllm:num_requests_waiting
}

func (s saturation) problems(threshold float64) []string {
	var p []string
	if !s.Saturated {
		p = append(p, "送判定請求前 picker /status 沒判飽和")
	}
	for i, w := range s.Waiting {
		if w < threshold {
			p = append(p, fmt.Sprintf("送判定請求前 sim-%c 的排隊數 %.0f，沒到門檻 %.0f", 'a'+i, w, threshold))
		}
	}
	return p
}

type saturatedObs struct {
	Pre                           saturation
	Sheddable, Critical, Standard reply
}

func judgeSaturated(o saturatedObs) []string {
	p := o.Pre.problems(1)
	if !o.Sheddable.shed() {
		p = append(p, "sheddable 應得 429 帶 Retry-After，實得 "+o.Sheddable.String())
	}
	if !o.Critical.completed() {
		p = append(p, "critical 應完成，實得 "+o.Critical.String())
	}
	if !o.Standard.completed() {
		p = append(p, "standard 應完成，實得 "+o.Standard.String())
	}
	return p
}

type oneFullObs struct {
	AFull, BFull, Saturated bool // 送請求前 /status
	Replies                 []reply
	ToA, ToB                int // 由 sim 的完成計數差算出
}

func judgeOneFull(o oneFullObs) []string {
	var p []string
	if !o.AFull || o.BFull {
		p = append(p, fmt.Sprintf("送請求前應只有 sim-a 滿，實際 sim-a full=%v、sim-b full=%v", o.AFull, o.BFull))
	}
	if o.Saturated {
		p = append(p, "只有一個滿時 picker 不該判飽和")
	}
	for i, r := range o.Replies {
		if !r.completed() {
			p = append(p, fmt.Sprintf("第 %d 筆 sheddable 應完成，實得 %s", i+1, r))
		}
	}
	n := len(o.Replies)
	if n == 0 || o.ToA+o.ToB != n {
		p = append(p, fmt.Sprintf("sim 完成計數對不上：送 %d 筆，sim-a %d、sim-b %d", n, o.ToA, o.ToB))
	}
	if o.ToB*10 < n*8 {
		p = append(p, fmt.Sprintf("閒的 sim-b 應收八成以上，實收 %d/%d", o.ToB, n))
	}
	return p
}

type slowObs struct {
	Limit time.Duration
	Reply reply
}

func judgeSlow(o slowObs) []string {
	r := o.Reply
	if !r.Timeout {
		return []string{fmt.Sprintf("設 %.0f 秒時限應逾時，實得 %s", o.Limit.Seconds(), r)}
	}
	lo, hi := o.Limit-500*time.Millisecond, o.Limit+1500*time.Millisecond
	if r.Elapsed < lo || r.Elapsed > hi {
		return []string{fmt.Sprintf("逾時應在 %.1f 到 %.1f 秒之間，實際 %.1f 秒", lo.Seconds(), hi.Seconds(), r.Elapsed.Seconds())}
	}
	return nil
}

type errorObs struct {
	Standard, Sheddable []reply
	Saturated           bool
	ShedSheddable       uint64
	Waiting             [2]float64
}

func judgeError(o errorObs) []string {
	var p []string
	all := append(append([]reply{}, o.Standard...), o.Sheddable...)
	if len(all) == 0 {
		p = append(p, "沒有送出請求")
	}
	for i, r := range all {
		if r.Err != "" || r.Status < 500 || r.Status > 599 || !strings.Contains(r.Body, simErrorBody) {
			p = append(p, fmt.Sprintf("第 %d 筆應收到 sim 回的 5xx，實得 %s body=%q", i+1, r, r.Body))
		}
	}
	if o.Saturated {
		p = append(p, "sim 回錯時 picker 不該判飽和")
	}
	if o.ShedSheddable != 0 {
		p = append(p, fmt.Sprintf("sim 回錯時不該丟 sheddable，/status 的 shed.sheddable=%d", o.ShedSheddable))
	}
	for i, w := range o.Waiting {
		if w != 0 {
			p = append(p, fmt.Sprintf("錯誤注入不該進排隊，sim-%c 排隊數 %.0f", 'a'+i, w))
		}
	}
	return p
}

type downObs struct {
	BUnhealthy            bool
	Replies               []reply // 只停 sim-b 時
	ToA                   int
	AUnhealthy, Saturated bool   // 兩個都停之後
	Sheddable             reply  // 兩個都停時送的 sheddable
	Rejected              uint64 // 兩個都停時 /status rejected_all_removed 的增量
	ARecovered            bool   // 重啟 sim-a 後 /status 顯示它健康
	AfterRecover          reply  // 恢復後送的一筆
}

// rejectLimit：全部摘除時要在這個時間內收到 503（閘道直接回，不連上游）。
const rejectLimit = time.Second

func (r reply) unavailable() bool {
	return r.Err == "" && r.Status == 503 && r.RetryAfter != "" && r.Elapsed <= rejectLimit
}

func judgeDown(o downObs) []string {
	var p []string
	if !o.BUnhealthy {
		p = append(p, "停掉 sim-b 後 /status 應顯示它不健康")
	}
	for i, r := range o.Replies {
		if !r.completed() {
			p = append(p, fmt.Sprintf("只停 sim-b 時第 %d 筆應完成，實得 %s", i+1, r))
		}
	}
	if len(o.Replies) == 0 || o.ToA != len(o.Replies) {
		p = append(p, fmt.Sprintf("只停 sim-b 時應全到 sim-a：送 %d 筆，sim-a 收 %d", len(o.Replies), o.ToA))
	}
	if !o.AUnhealthy {
		p = append(p, "兩個都停後 /status 應顯示 sim-a 不健康")
	}
	if o.Saturated {
		p = append(p, "兩個都停時不該判飽和（沒有能評分的實例算未知）")
	}
	if !o.Sheddable.unavailable() {
		p = append(p, fmt.Sprintf("兩個都停時應在 %.0f 秒內得 503 帶 Retry-After（不是 429），實得 %s", rejectLimit.Seconds(), o.Sheddable))
	}
	if o.Rejected != 1 {
		p = append(p, fmt.Sprintf("兩個都停時 /status 的 rejected_all_removed 應加 1，實際加 %d", o.Rejected))
	}
	if !o.ARecovered {
		p = append(p, "重啟 sim-a 後 /status 應顯示它健康")
	}
	if !o.AfterRecover.completed() {
		p = append(p, "重啟 sim-a 後的請求應完成，實得 "+o.AfterRecover.String())
	}
	return p
}

// 一個實例掛掉（round_robin）：設 fallback.when_all_removed: round_robin 的舊行為，
// 兩個都停時退路送到已停的實例，請求掛到呼叫端時限。
type downRRObs struct {
	Unhealthy bool // 兩個都停後 /status 都不健康
	Limit     time.Duration
	Reply     reply
	Rejected  uint64
}

func judgeDownRR(o downRRObs) []string {
	var p []string
	if !o.Unhealthy {
		p = append(p, "兩個都停後 /status 應顯示兩個都不健康")
	}
	if o.Rejected != 0 {
		p = append(p, fmt.Sprintf("round_robin 不該拒收，rejected_all_removed=%d", o.Rejected))
	}
	lo := o.Limit - 500*time.Millisecond
	if !o.Reply.Timeout || o.Reply.Elapsed < lo {
		p = append(p, fmt.Sprintf("round_robin 時應掛到 %.0f 秒時限，實得 %s", o.Limit.Seconds(), o.Reply))
	}
	return p
}

type priorityObs struct {
	Pre                               saturation
	SourceOnly, SourceCritical, Plain reply
}

func judgePriority(o priorityObs) []string {
	p := o.Pre.problems(1)
	if !o.SourceOnly.shed() {
		p = append(p, "只帶呼叫來源（對到 sheddable）應得 429 帶 Retry-After，實得 "+o.SourceOnly.String())
	}
	if !o.SourceCritical.completed() {
		p = append(p, "呼叫來源加 critical 標頭應完成，實得 "+o.SourceCritical.String())
	}
	if !o.Plain.completed() {
		p = append(p, "什麼都不帶（standard）應完成，實得 "+o.Plain.String())
	}
	return p
}

// 斷線：量呼叫端斷線後 sim 多久不再執行這筆。沒中止記 -1。
type disconnectObs struct {
	Generation   time.Duration // 不斷線時整段生成大約多久
	DirectAbort  time.Duration // 對照：直連 sim 斷線
	GatewayAbort time.Duration // 經閘道斷線
}

// judgeDisconnect 回傳不合的項目、印給人看的結果，以及結果是否跟已知限制不同。
// 對照組（直連）沒中止時量法失效，算不過，不能因為量不到就恆過。
func judgeDisconnect(o disconnectObs) (problems []string, note string, changed bool) {
	aborted := func(d time.Duration) bool { return d >= 0 && d < o.Generation/3 }
	if !aborted(o.DirectAbort) {
		problems = append(problems, fmt.Sprintf("對照組失效：直連 sim 斷線後沒在 %.1f 秒內中止（%s），這個量法分不出中止與否", (o.Generation/3).Seconds(), fmtAbort(o.DirectAbort)))
	}
	if aborted(o.GatewayAbort) {
		return problems, fmt.Sprintf("結果改變：經閘道斷線後 sim 也中止了，%s（直連對照 %s）。已知限制可能已解，請更新 README「已知限制」", fmtAbort(o.GatewayAbort), fmtAbort(o.DirectAbort)), true
	}
	return problems, fmt.Sprintf("已知限制：經閘道斷線後 sim 照樣生成，%s（直連對照 %s）", fmtAbort(o.GatewayAbort), fmtAbort(o.DirectAbort)), false
}

func fmtAbort(d time.Duration) string {
	if d < 0 {
		return "量測時間內一直在執行"
	}
	return fmt.Sprintf("%.1f 秒後不再執行", d.Seconds())
}
