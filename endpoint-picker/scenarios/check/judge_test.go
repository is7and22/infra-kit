package main

import (
	"strings"
	"testing"
	"time"
)

var (
	ok200 = reply{Status: 200, Done: true, Elapsed: time.Second}
	shed  = reply{Status: 429, RetryAfter: "2"}
	full  = saturation{Saturated: true, Waiting: [2]float64{2, 1}}
)

// 每個情境：好的觀測值要過；每種改錯（門檻調高、拿掉標頭、改延遲造成的結果）各自要紅。
func check(t *testing.T, name string, problems []string, wantFail bool) {
	t.Helper()
	if got := len(problems) > 0; got != wantFail {
		t.Errorf("%s：要不過=%v，實際不合項目 %q", name, wantFail, problems)
	}
}

func TestSaturated(t *testing.T) {
	good := saturatedObs{Pre: full, Sheddable: shed, Critical: ok200, Standard: ok200}
	check(t, "好的", judgeSaturated(good), false)

	o := good
	o.Pre.Saturated = false // 先打後等：picker 還沒判飽和
	check(t, "送前沒飽和", judgeSaturated(o), true)
	o = good
	o.Pre.Waiting[1] = 0 // sim 排隊數沒上去
	check(t, "sim 沒排隊", judgeSaturated(o), true)
	o = good
	o.Sheddable = ok200 // 門檻調高：sheddable 照收
	check(t, "sheddable 沒被丟", judgeSaturated(o), true)
	o = good
	o.Sheddable = reply{Status: 429} // 少 Retry-After
	check(t, "429 沒 Retry-After", judgeSaturated(o), true)
	o = good
	o.Critical = shed
	check(t, "critical 被丟", judgeSaturated(o), true)
	o = good
	o.Standard = reply{Status: 200} // 串流沒收完
	check(t, "standard 沒完成", judgeSaturated(o), true)
}

func TestOneFull(t *testing.T) {
	rs := func(n int, r reply) []reply {
		out := make([]reply, n)
		for i := range out {
			out[i] = r
		}
		return out
	}
	good := oneFullObs{AFull: true, Replies: rs(10, ok200), ToA: 1, ToB: 9}
	check(t, "好的", judgeOneFull(good), false)

	o := good
	o.ToA, o.ToB = 5, 5 // 延遲相同：平均分
	check(t, "平均分", judgeOneFull(o), true)
	o = good
	o.AFull = false
	check(t, "sim-a 沒滿", judgeOneFull(o), true)
	o = good
	o.Saturated = true
	check(t, "判成飽和", judgeOneFull(o), true)
	o = good
	o.Replies = append(rs(9, ok200), shed) // sheddable 被丟
	check(t, "sheddable 被丟", judgeOneFull(o), true)
	o = good
	o.ToA, o.ToB = 0, 9 // 計數對不上
	check(t, "計數對不上", judgeOneFull(o), true)
}

func TestSlow(t *testing.T) {
	good := slowObs{Limit: 5 * time.Second, Reply: reply{Err: "deadline", Timeout: true, Elapsed: 5 * time.Second}}
	check(t, "好的", judgeSlow(good), false)

	o := good
	o.Reply = ok200 // 首字改快：沒逾時
	check(t, "沒逾時", judgeSlow(o), true)
	o = good
	o.Reply.Elapsed = 9 * time.Second
	check(t, "逾時太晚", judgeSlow(o), true)
	o = good
	o.Reply = reply{Err: "connection refused", Elapsed: 10 * time.Millisecond}
	check(t, "連線錯不算逾時", judgeSlow(o), true)
}

func TestError(t *testing.T) {
	simErr := reply{Status: 503, Body: `{"error":{"message":"` + simErrorBody + `"}}`}
	good := errorObs{Standard: []reply{simErr}, Sheddable: []reply{simErr}}
	check(t, "好的", judgeError(good), false)

	o := good
	o.Sheddable = []reply{shed} // 改成 rate_limit 或被當飽和丟掉
	check(t, "得 429", judgeError(o), true)
	o = good
	o.Standard = []reply{{Status: 503, Body: "no backends available"}} // 閘道自己回的 5xx
	check(t, "閘道回的 5xx", judgeError(o), true)
	o = good
	o.Saturated = true
	check(t, "判飽和", judgeError(o), true)
	o = good
	o.ShedSheddable = 1
	check(t, "丟了 sheddable", judgeError(o), true)
	o = good
	o.Waiting = [2]float64{0, 3}
	check(t, "錯誤進了排隊", judgeError(o), true)
	check(t, "沒送請求", judgeError(errorObs{}), true)
}

func TestDown(t *testing.T) {
	unavail := reply{Status: 503, RetryAfter: "2", Elapsed: 20 * time.Millisecond}
	good := downObs{BUnhealthy: true, Replies: []reply{ok200, ok200}, ToA: 2, AUnhealthy: true,
		Sheddable: unavail, Rejected: 1, ARecovered: true, AfterRecover: ok200}
	check(t, "好的", judgeDown(good), false)

	o := good
	o.BUnhealthy, o.ToA = false, 1 // 沒停 sim-b
	check(t, "sim-b 還健康", judgeDown(o), true)
	o = good
	o.ToA = 1
	check(t, "沒全到 sim-a", judgeDown(o), true)
	o = good
	o.Replies = []reply{ok200, {Status: 503}}
	check(t, "有請求失敗", judgeDown(o), true)
	o = good
	o.Saturated = true
	check(t, "全停判飽和", judgeDown(o), true)
	o = good
	o.Sheddable = shed
	check(t, "全停丟 sheddable", judgeDown(o), true)
	o = good
	o.Sheddable = reply{Err: "context deadline exceeded", Timeout: true, Elapsed: 5 * time.Second} // 舊行為：退路送到已停的實例
	check(t, "全停掛到時限", judgeDown(o), true)
	o = good
	o.Sheddable = reply{Status: 503, RetryAfter: "2", Elapsed: 3 * time.Second}
	check(t, "503 超過 1 秒", judgeDown(o), true)
	o = good
	o.Sheddable = reply{Status: 503, Elapsed: 20 * time.Millisecond}
	check(t, "503 沒 Retry-After", judgeDown(o), true)
	o = good
	o.Rejected = 0
	check(t, "拒收沒計數", judgeDown(o), true)
	o = good
	o.ARecovered = false
	check(t, "重啟後還不健康", judgeDown(o), true)
	o = good
	o.AfterRecover = unavail // 恢復後仍拒收
	check(t, "恢復後仍回 503", judgeDown(o), true)
}

func TestDownRR(t *testing.T) {
	good := downRRObs{Unhealthy: true, Limit: 5 * time.Second,
		Reply: reply{Err: "context deadline exceeded", Timeout: true, Elapsed: 5 * time.Second}}
	check(t, "好的", judgeDownRR(good), false)

	o := good
	o.Reply = reply{Status: 503, RetryAfter: "2", Elapsed: 20 * time.Millisecond} // round_robin 沒生效
	check(t, "設了 round_robin 仍回 503", judgeDownRR(o), true)
	o = good
	o.Rejected = 1
	check(t, "有拒收計數", judgeDownRR(o), true)
	o = good
	o.Unhealthy = false
	check(t, "沒摘除", judgeDownRR(o), true)
}

func TestPriority(t *testing.T) {
	good := priorityObs{Pre: full, SourceOnly: shed, SourceCritical: ok200, Plain: ok200}
	check(t, "好的", judgePriority(good), false)

	o := good
	o.SourceOnly = ok200 // 拿掉呼叫來源對應
	check(t, "來源沒對到 sheddable", judgePriority(o), true)
	o = good
	o.SourceCritical = shed // 標頭沒優先於來源
	check(t, "critical 標頭被丟", judgePriority(o), true)
	o = good
	o.Plain = shed
	check(t, "不帶標頭被丟", judgePriority(o), true)
	o = good
	o.Pre.Saturated = false
	check(t, "送前沒飽和", judgePriority(o), true)
}

func TestDisconnect(t *testing.T) {
	gen := 10 * time.Second
	p, note, changed := judgeDisconnect(disconnectObs{Generation: gen, DirectAbort: 800 * time.Millisecond, GatewayAbort: 9 * time.Second})
	if len(p) != 0 || changed || !strings.HasPrefix(note, "已知限制") {
		t.Errorf("照已知限制：p=%q note=%q changed=%v", p, note, changed)
	}
	p, note, changed = judgeDisconnect(disconnectObs{Generation: gen, DirectAbort: 800 * time.Millisecond, GatewayAbort: time.Second})
	if len(p) != 0 || !changed || !strings.HasPrefix(note, "結果改變") {
		t.Errorf("結果改變要印出：p=%q note=%q changed=%v", p, note, changed)
	}
	// 對照組沒中止：量法失效，不能恆過
	p, _, _ = judgeDisconnect(disconnectObs{Generation: gen, DirectAbort: -1, GatewayAbort: -1})
	if len(p) == 0 {
		t.Error("對照組沒中止時要不過")
	}
}

func TestMetricSum(t *testing.T) {
	text := `# HELP vllm:request_success_total x
vllm:request_success_total{finished_reason="stop",model_name="m"} 3
vllm:request_success_total{finished_reason="length",model_name="m"} 4
vllm:num_requests_running{model_name="m"} 1
vllm:num_requests_running_other 9
`
	if v, ok := metricSum(text, "vllm:request_success_total"); !ok || v != 7 {
		t.Errorf("success_total = %v %v", v, ok)
	}
	if v, ok := metricSum(text, "vllm:num_requests_running"); !ok || v != 1 {
		t.Errorf("running = %v %v（前綴相同的指標不該算進來）", v, ok)
	}
	if _, ok := metricSum(text, "vllm:num_requests_waiting"); ok {
		t.Error("沒有的指標要回 false")
	}
}
