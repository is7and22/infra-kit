package main

import (
	"strings"
	"testing"
	"time"
)

// 下面的 body 是 2026-12-17 經 agentgateway v1.7.0 實測收到的（vLLM 的是 inference-sim v1.1.0）。
const (
	pickerShedBody   = `{"error":{"message":"all inference instances are saturated; retry later","type":"overloaded","code":429}}`
	pickerUnavailBod = `{"error":{"message":"no inference instance is available; retry later","type":"unavailable","code":503}}`
	simServerErrBody = `{"error":{"message":"The server is overloaded or not ready yet.","type":"InternalServerError","param":null,"code":503}}`
	simRateLimitBody = `{"error":{"message":"Rate limit reached for m in organization org-xxx on requests per min (RPM): Limit 3, Used 3, Requested 1.","type":"RateLimitError","param":null,"code":429}}`
	simNotFoundBody  = `{"error":{"message":"The model ` + "`nope`" + ` does not exist.","type":"NotFoundError","param":null,"code":404}}`
)

var (
	ok200   = reply{Status: 200, Done: true, Elapsed: time.Second}
	shed    = reply{Status: 429, RetryAfter: "2", Body: pickerShedBody}
	unavail = reply{Status: 503, RetryAfter: "2", Body: pickerUnavailBod, Elapsed: 20 * time.Millisecond}
	simErr  = reply{Status: 503, Body: simServerErrBody}
	full    = saturation{Saturated: true, Waiting: [2]float64{2, 1}}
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
	o.Sheddable = reply{Status: 429, Body: pickerShedBody} // 少 Retry-After
	check(t, "429 沒 Retry-After", judgeSaturated(o), true)
	o = good
	o.Sheddable = reply{Status: 429, RetryAfter: "2", Body: simRateLimitBody} // vLLM 回的 429，不是 picker 丟的
	check(t, "vLLM 的 429", judgeSaturated(o), true)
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
	good := errorObs{Standard: []reply{simErr}, Sheddable: []reply{simErr}}
	check(t, "好的", judgeError(good), false)

	o := good
	o.Sheddable = []reply{shed} // 改成 rate_limit 或被當飽和丟掉
	check(t, "得 429", judgeError(o), true)
	o = good
	o.Standard = []reply{{Status: 503, Body: "no backends available"}} // 閘道自己回的 5xx
	check(t, "閘道回的 5xx", judgeError(o), true)
	o = good
	o.Standard = []reply{unavail} // picker 全部摘除的 503
	check(t, "picker 回的 503", judgeError(o), true)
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
	o.Sheddable = unavail
	o.Sheddable.Elapsed = 3 * time.Second
	check(t, "503 超過 1 秒", judgeDown(o), true)
	o = good
	o.Sheddable = reply{Status: 503, Body: pickerUnavailBod, Elapsed: 20 * time.Millisecond}
	check(t, "503 沒 Retry-After", judgeDown(o), true)
	o = good
	o.Sheddable = reply{Status: 503, Body: "no backends available", Elapsed: 20 * time.Millisecond}
	check(t, "閘道位址對不上的 503", judgeDown(o), true)
	o = good
	o.Sheddable = reply{Status: 503, RetryAfter: "2", Body: simServerErrBody, Elapsed: 20 * time.Millisecond}
	check(t, "vLLM 的 503", judgeDown(o), true)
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
	o.Reply = unavail // round_robin 沒生效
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

// 表上每一種結果各一份實測的樣本，分類要對；三種 503、兩種 429 要分得開。
func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		r    reply
		want string
	}{
		{"串流完成", ok200, kindDone},
		{"200 沒收到 [DONE]", reply{Status: 200}, kindCutOff},
		{"呼叫端時限", reply{Err: "context deadline exceeded", Timeout: true}, kindTimeout},
		{"連線錯", reply{Err: "connection refused"}, kindUnclassable},
		{"picker 429", shed, kindShed},
		{"vLLM 429", reply{Status: 429, Body: simRateLimitBody}, kindUpstream},
		{"picker 503", unavail, kindAllRemoved},
		{"閘道 503", reply{Status: 503, Body: "no backends available"}, kindNoBackend},
		{"閘道 503 連線被拒", reply{Status: 503, Body: "connection refused"}, kindRefused},
		{"vLLM 503", simErr, kindUpstream},
		{"閘道 500", reply{Status: 500, Body: "external processing failed"}, kindExtProc},
		{"閘道 504", reply{Status: 504, Body: "request timeout"}, kindGWTimeout},
		{"閘道 404", reply{Status: 404, Body: "route not found"}, kindNoRoute},
		{"vLLM 404", reply{Status: 404, Body: simNotFoundBody}, kindUpstream},
		// 分辨要同時看碼、Retry-After 與 body，少一樣就不算 picker 回的
		{"overloaded 沒 Retry-After", reply{Status: 429, Body: pickerShedBody}, kindUpstream},
		{"unavailable 配錯碼", reply{Status: 500, RetryAfter: "2", Body: pickerUnavailBod}, kindUpstream},
		{"不認得的純文字", reply{Status: 502, Body: "bad gateway"}, kindUnclassable},
	}
	for _, c := range cases {
		if got := classify(c.r); got != c.want {
			t.Errorf("%s：分類「%s」，要「%s」", c.name, got, c.want)
		}
	}
}

func TestUpstream(t *testing.T) {
	good := upstreamObs{
		WrongModel: reply{Status: 404, Body: simNotFoundBody},
		TooLong:    reply{Status: 400, Body: `{"error":{"message":"too long","type":"BadRequestError","param":null,"code":400}}`},
		RateLimit:  reply{Status: 429, Body: simRateLimitBody},
		BadKey:     reply{Status: 401, Body: `{"error":{"message":"Incorrect API key provided.","type":"AuthenticationError","param":null,"code":401}}`},
		NoRoute:    reply{Status: 404, Body: "route not found"},
	}
	check(t, "好的", judgeUpstream(good), false)

	o := good
	o.RateLimit = shed // 被 picker 丟掉，沒到 vLLM
	check(t, "429 是 picker 回的", judgeUpstream(o), true)
	o = good
	o.WrongModel = reply{Status: 404, Body: "route not found"} // 閘道沒轉發
	check(t, "404 是閘道回的", judgeUpstream(o), true)
	o = good
	o.TooLong = ok200 // 長度沒檢查
	check(t, "提示太長照收", judgeUpstream(o), true)
	o = good
	o.BadKey.RetryAfter = "1"
	check(t, "vLLM 的錯帶 Retry-After", judgeUpstream(o), true)
	o = good
	o.NoRoute = reply{Status: 404, Body: simNotFoundBody}
	check(t, "沒有的路徑送到 vLLM", judgeUpstream(o), true)
	o = good
	o.ShedAfter = 1
	check(t, "算進丟棄計數", judgeUpstream(o), true)
	o = good
	o.RejectDelta = 1
	check(t, "算進拒收計數", judgeUpstream(o), true)
}

func TestMismatch(t *testing.T) {
	noBackend := reply{Status: 503, Body: "no backends available"}
	good := mismatchObs{Replies: []reply{noBackend, noBackend}, PickerHealth: true}
	check(t, "好的", judgeMismatch(good), false)

	o := good
	o.Replies = []reply{noBackend, ok200} // 閘道設定有重新產出
	check(t, "有一筆完成", judgeMismatch(o), true)
	o = good
	o.Replies = []reply{unavail} // 是 picker 的 503
	check(t, "picker 的 503", judgeMismatch(o), true)
	o = good
	o.Replies = []reply{{Status: 503, RetryAfter: "2", Body: "no backends available"}}
	check(t, "帶 Retry-After", judgeMismatch(o), true)
	o = good
	o.PickerHealth = false
	check(t, "picker 看到實例不健康", judgeMismatch(o), true)
	o = good
	o.RejectDelta = 1
	check(t, "算進拒收", judgeMismatch(o), true)
	check(t, "沒送請求", judgeMismatch(mismatchObs{PickerHealth: true}), true)
}

func TestGWTimeout(t *testing.T) {
	good := gwTimeoutObs{Timeout: 2 * time.Second, Reply: reply{Status: 504, Body: "request timeout", Elapsed: 2 * time.Second}}
	check(t, "好的", judgeGWTimeout(good), false)

	o := good
	o.Reply = reply{Err: "context deadline exceeded", Timeout: true, Elapsed: 10 * time.Second} // 沒設 request_timeout
	check(t, "掛到呼叫端時限", judgeGWTimeout(o), true)
	o = good
	o.Reply.Elapsed = 5 * time.Second
	check(t, "504 太晚", judgeGWTimeout(o), true)
	o = good
	o.Reply = reply{Status: 503, Body: simServerErrBody, Elapsed: 2 * time.Second}
	check(t, "不是閘道的 504", judgeGWTimeout(o), true)
}

func TestCutOff(t *testing.T) {
	good := cutOffObs{Limit: 15 * time.Second, Reply: reply{Status: 200, Elapsed: 1100 * time.Millisecond}}
	check(t, "好的", judgeCutOff(good), false)

	o := good
	o.Reply = ok200 // 沒 kill 到
	check(t, "串流完成", judgeCutOff(o), true)
	o = good
	o.Reply = reply{Status: 200, Err: "unexpected EOF", Elapsed: time.Second}
	check(t, "讀 body 有錯", judgeCutOff(o), true)
	o = good
	o.Reply = reply{Err: "context deadline exceeded", Timeout: true, Elapsed: 15 * time.Second}
	check(t, "掛到時限", judgeCutOff(o), true)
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
