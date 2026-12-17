//go:build e2e

// 由 run.sh 起好容器後執行，直接跑會因為缺環境變數而略過。
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/fakevllm"
)

var (
	gateway = os.Getenv("E2E_GATEWAY")
	status  = os.Getenv("E2E_STATUS")
	pickerC = os.Getenv("E2E_PICKER_CONTAINER")
	u1C     = os.Getenv("E2E_U1_CONTAINER") // u1 與 u1b 兩個行程所在的容器
	fakes   = map[string]string{}
	fromRe  = regexp.MustCompile(`"from":"([^"]+)"`)
)

func setup(t *testing.T) {
	if gateway == "" || status == "" || pickerC == "" || u1C == "" {
		t.Skip("要由 run.sh 執行")
	}
	for _, kv := range strings.Split(os.Getenv("E2E_FAKES"), ",") {
		n, u, _ := strings.Cut(kv, "=")
		fakes[n] = u
	}
}

func setMetrics(t *testing.T, m map[string]fakevllm.Metrics) {
	t.Helper()
	for n, v := range m {
		b, _ := json.Marshal(v)
		resp, err := http.Post(fakes[n]+"/admin/metrics", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
}

// allBut 讓 target 以外都有負載，target 成為最低分。
func allBut(target string) map[string]fakevllm.Metrics {
	m := map[string]fakevllm.Metrics{}
	for n := range fakes {
		m[n] = fakevllm.Metrics{Running: 10}
	}
	m[target] = fakevllm.Metrics{}
	return m
}

// 輪詢間隔 1 秒；等兩輪讓新指標生效、送出筆數歸零。
func waitPolls() { time.Sleep(2200 * time.Millisecond) }

type result struct {
	status int
	body   []byte
	events int
	ttfb   time.Duration
	from   string
}

func chat(t *testing.T, base string) result {
	t.Helper()
	start := time.Now()
	resp, err := http.Post(base+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := result{status: resp.StatusCode}
	buf := make([]byte, 32*1024)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 && r.ttfb == 0 {
			r.ttfb = time.Since(start)
		}
		r.body = append(r.body, buf[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	r.events = strings.Count(string(r.body), "\n\n")
	if m := fromRe.FindSubmatch(r.body); m != nil {
		r.from = string(m[1])
	}
	return r
}

func waitReady(t *testing.T, timeout time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < timeout {
		resp, err := http.Get(status + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return time.Since(start)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%v 內沒有就緒", timeout)
	return 0
}

func docker(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker %v：%v\n%s", args, err, out)
	}
}

// post 送一筆並讀完 body；回傳回應與 body。
func post(t *testing.T, base string, kv ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/chat/completions",
		strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func getBody(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(getBody(t, url)), v); err != nil {
		t.Fatal(err)
	}
}

// totalRequests 是所有假實例收過的生成請求筆數加總。
func totalRequests(t *testing.T) int {
	t.Helper()
	n := 0
	for _, u := range fakes {
		v, err := strconv.Atoi(strings.TrimSpace(getBody(t, u+"/admin/requests")))
		if err != nil {
			t.Fatal(err)
		}
		n += v
	}
	return n
}

func fakeStreams(t *testing.T, name string) fakevllm.Streams {
	t.Helper()
	var st fakevllm.Streams
	getJSON(t, fakes[name]+"/admin/streams", &st)
	return st
}

func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

func TestEndToEnd(t *testing.T) {
	setup(t)
	waitReady(t, 30*time.Second)

	t.Run("請求送到 picker 選的實例", func(t *testing.T) {
		for _, target := range []string{"u2", "u1b", "u3"} {
			setMetrics(t, allBut(target))
			waitPolls()
			for i := 0; i < 3; i++ {
				r := chat(t, gateway)
				if r.status != 200 || r.from != target {
					t.Fatalf("目標 %s，第 %d 筆：HTTP %d，由 %q 回應", target, i+1, r.status, r.from)
				}
			}
		}
	})

	t.Run("串流逐塊原樣送回並記錄首字延遲", func(t *testing.T) {
		setMetrics(t, allBut("u3"))
		waitPolls()
		via := chat(t, gateway)
		direct := chat(t, fakes["u3"])
		if via.from != "u3" || !bytes.Equal(via.body, direct.body) || via.events != direct.events {
			t.Fatalf("經閘道與直連不一致：from=%s，塊數 %d／%d\n經閘道：%q\n直連：%q",
				via.from, via.events, direct.events, via.body, direct.body)
		}
		var dv, dd []time.Duration
		for i := 0; i < 20; i++ {
			dv = append(dv, chat(t, gateway).ttfb)
			dd = append(dd, chat(t, fakes["u3"]).ttfb)
		}
		mv, md := median(dv), median(dd)
		t.Logf("塊數 %d，內容一致（%d bytes）", via.events, len(via.body))
		t.Logf("首字延遲中位數（各 20 筆）：直連 %.1f ms，經閘道 %.1f ms，差 %.1f ms",
			float64(md.Microseconds())/1000, float64(mv.Microseconds())/1000, float64((mv-md).Microseconds())/1000)
	})

	t.Run("全部摘除時閘道立即回 503，恢復後轉發", func(t *testing.T) {
		m := map[string]fakevllm.Metrics{}
		for n := range fakes {
			m[n] = fakevllm.Metrics{Status: 500}
		}
		setMetrics(t, m)
		time.Sleep(4 * time.Second) // 連續 3 次失敗
		var st struct {
			AnyScored bool   `json:"any_scored"`
			Rejected  uint64 `json:"rejected_all_removed"`
		}
		getJSON(t, status+"/status", &st)
		if st.AnyScored {
			t.Fatal("全部 metrics 回 500 後 /status 仍說有實例能評分")
		}
		rejectedBefore := st.Rejected
		before := totalRequests(t)
		for _, h := range [][]string{{"x-inference-priority", "critical"}, {"x-inference-priority", "sheddable"}} {
			start := time.Now()
			resp, body := post(t, gateway, h...)
			if el := time.Since(start); resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "2" || el > time.Second {
				t.Fatalf("%v：預期 1 秒內 503 且 Retry-After 2，實際 HTTP %d、Retry-After %q、%v", h, resp.StatusCode, resp.Header.Get("Retry-After"), el)
			}
			// README「回應碼」：picker 的 503 用 body 的 error.type 跟閘道、vLLM 的 503 分開
			if !strings.Contains(body, `"type":"unavailable"`) {
				t.Fatalf("%v：503 的 body 應有 \"type\":\"unavailable\"，實際 %q", h, body)
			}
		}
		if after := totalRequests(t); after != before {
			t.Fatalf("503 的請求不應送到上游：上游收到 %d 筆", after-before)
		}
		getJSON(t, status+"/status", &st)
		if st.Rejected-rejectedBefore != 2 {
			t.Fatalf("/status 的 rejected_all_removed 應加 2，實際 %d → %d", rejectedBefore, st.Rejected)
		}
		if body := getBody(t, status+"/metrics"); !strings.Contains(body, "endpoint_picker_rejected_all_removed_total ") {
			t.Fatalf("/metrics 沒有拒收計數：\n%s", body)
		}
		setMetrics(t, allBut("u2"))
		waitPolls()
		if r := chat(t, gateway); r.status != 200 || r.from != "u2" {
			t.Fatalf("恢復後應轉發到 u2，實際 HTTP %d、%s", r.status, r.from)
		}
	})

	t.Run("飽和時 sheddable 回 429 不轉發，其他照轉發", func(t *testing.T) {
		m := map[string]fakevllm.Metrics{}
		for n := range fakes {
			m[n] = fakevllm.Metrics{Waiting: 10} // picker.yaml 的 waiting_threshold 是 5
		}
		setMetrics(t, m)
		waitPolls()
		before := totalRequests(t)
		for _, h := range [][]string{{"x-inference-priority", "sheddable"}, {"x-caller", "batch-job"}} {
			resp, body := post(t, gateway, h...)
			if resp.StatusCode != 429 || resp.Header.Get("Retry-After") != "2" {
				t.Fatalf("%v：預期 429 且 Retry-After 2，實際 HTTP %d、Retry-After %q", h, resp.StatusCode, resp.Header.Get("Retry-After"))
			}
			if !strings.Contains(body, `"type":"overloaded"`) {
				t.Fatalf("%v：429 的 body 應有 \"type\":\"overloaded\"，實際 %q", h, body)
			}
		}
		if after := totalRequests(t); after != before {
			t.Fatalf("429 的請求不應送到上游：上游收到 %d 筆", after-before)
		}
		for _, h := range [][]string{{"x-inference-priority", "critical"}, {"x-inference-priority", "standard"}, {"x-caller", "batch-job", "x-inference-priority", "critical"}} {
			if resp, _ := post(t, gateway, h...); resp.StatusCode != 200 {
				t.Fatalf("%v：飽和時應轉發，實際 HTTP %d", h, resp.StatusCode)
			}
		}
		var st struct {
			Saturated bool              `json:"saturated"`
			Shed      map[string]uint64 `json:"shed"`
		}
		getJSON(t, status+"/status", &st)
		if !st.Saturated || st.Shed["sheddable"] != 2 || st.Shed["critical"] != 0 || st.Shed["standard"] != 0 {
			t.Fatalf("/status：saturated=%v shed=%v", st.Saturated, st.Shed)
		}
		body := getBody(t, status+"/metrics")
		for _, want := range []string{"endpoint_picker_saturated 1", `endpoint_picker_shed_total{priority="sheddable"} 2`} {
			if !strings.Contains(body, want) {
				t.Fatalf("/metrics 沒有 %q：\n%s", want, body)
			}
		}
		setMetrics(t, allBut("u2"))
		waitPolls()
		if resp, _ := post(t, gateway, "x-inference-priority", "sheddable"); resp.StatusCode != 200 {
			t.Fatalf("不飽和後 sheddable 應轉發，實際 HTTP %d", resp.StatusCode)
		}
	})

	t.Run("呼叫端斷線後上游連線多久關閉", func(t *testing.T) {
		setMetrics(t, allBut("u2"))
		waitPolls()
		before := fakeStreams(t, "u2")
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, gateway+"/v1/chat/completions",
			strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-fake-chunks", "100") // 每塊 50 ms，約 5 秒
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 1024)
		if _, err := resp.Body.Read(buf); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		cancel() // 關掉呼叫端的 TCP 連線
		resp.Body.Close()
		closed := time.Now()
		for time.Since(closed) < 7*time.Second {
			st := fakeStreams(t, "u2")
			if st.Cancelled > before.Cancelled {
				d := time.UnixMilli(st.LastCancelUnixMilli).Sub(closed)
				t.Logf("呼叫端斷線後 %.0f ms 上游看到連線關閉", float64(d.Milliseconds()))
				return
			}
			if st.Completed > before.Completed {
				t.Logf("呼叫端斷線後上游仍送完整段串流（%.1f 秒後送完），沒有收到斷線", time.Since(closed).Seconds())
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("7 秒內上游既沒送完也沒看到斷線")
	})

	t.Run("停掉 picker 時閘道回 500，重啟後恢復", func(t *testing.T) {
		for _, how := range []string{"stop", "kill"} {
			if how == "stop" {
				docker(t, "stop", "-t", "5", pickerC)
			} else {
				docker(t, "kill", "-s", "KILL", pickerC)
			}
			start := time.Now()
			r := chat(t, gateway)
			if r.status != 500 || strings.TrimSpace(string(r.body)) != "external processing failed" {
				t.Fatalf("picker %s 後預期 HTTP 500 與 body「external processing failed」，實際 %d：%q", how, r.status, r.body)
			}
			t.Logf("picker %s 後：HTTP %d，花 %.1f ms", how, r.status, float64(time.Since(start).Microseconds())/1000)

			start = time.Now()
			docker(t, "start", pickerC)
			started := time.Since(start)
			ready := waitReady(t, 30*time.Second) + started
			r = chat(t, gateway)
			if r.status != 200 {
				t.Fatalf("picker 就緒後預期 HTTP 200，實際 %d", r.status)
			}
			t.Logf("picker %s 後重啟：docker start 回來 %.0f ms，到 /readyz 就緒共 %.0f ms，之後請求 HTTP %d（%s）",
				how, float64(started.Milliseconds()), float64(ready.Milliseconds()), r.status, r.from)
		}
	})

	t.Run("實例行程掛了、主機還在時閘道回 503 connection refused", func(t *testing.T) {
		// u1b 最閒；停掉它的行程（容器與 IP 還在），摘除前 picker 照上一次的指標仍選它
		setMetrics(t, allBut("u1b"))
		waitPolls()
		docker(t, "exec", u1C, "pkill", "-f", "name u1b")
		defer docker(t, "exec", "-d", u1C, "fake-vllm", "-listen", "0.0.0.0:8001", "-name", "u1b")
		start := time.Now()
		resp, body := post(t, gateway)
		el := time.Since(start)
		// README「回應碼」：閘道自己回的是 text/plain 固定字串、不帶 Retry-After，跟 picker 的 503 分得開
		if resp.StatusCode != 503 || strings.TrimSpace(body) != "connection refused" || resp.Header.Get("Retry-After") != "" {
			t.Fatalf("預期 503、body「connection refused」、不帶 Retry-After，實際 HTTP %d、%q、Retry-After %q", resp.StatusCode, body, resp.Header.Get("Retry-After"))
		}
		if el > time.Second {
			t.Fatalf("連線被拒應立即回，實際 %v", el)
		}
		t.Logf("u1b 行程停掉後：HTTP %d %q，花 %.1f ms", resp.StatusCode, strings.TrimSpace(body), float64(el.Microseconds())/1000)
	})
}
