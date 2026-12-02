//go:build e2e

// 由 run.sh 起好容器後執行，直接跑會因為缺環境變數而略過。
package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/fakevllm"
)

var (
	gateway = os.Getenv("E2E_GATEWAY")
	status  = os.Getenv("E2E_STATUS")
	pickerC = os.Getenv("E2E_PICKER_CONTAINER")
	fakes   = map[string]string{}
	fromRe  = regexp.MustCompile(`"from":"([^"]+)"`)
)

func setup(t *testing.T) {
	if gateway == "" || status == "" || pickerC == "" {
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

	t.Run("全部 metrics 回 500 時走退路仍送達", func(t *testing.T) {
		m := map[string]fakevllm.Metrics{}
		for n := range fakes {
			m[n] = fakevllm.Metrics{Status: 500}
		}
		setMetrics(t, m)
		time.Sleep(4 * time.Second) // 連續 3 次失敗
		resp, err := http.Get(status + "/status")
		if err != nil {
			t.Fatal(err)
		}
		var st struct {
			AnyScored bool `json:"any_scored"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&st)
		resp.Body.Close()
		if st.AnyScored {
			t.Fatal("全部 metrics 回 500 後 /status 仍說有實例能評分")
		}
		seen := map[string]bool{}
		for i := 0; i < 4; i++ {
			r := chat(t, gateway)
			if r.status != 200 {
				t.Fatalf("退路時第 %d 筆 HTTP %d", i+1, r.status)
			}
			seen[r.from] = true
		}
		if len(seen) != 4 {
			t.Fatalf("退路應輪流選 4 個實例，實際 %v", seen)
		}
		setMetrics(t, allBut("u2"))
		waitPolls()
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
			if r.status != 500 {
				t.Fatalf("picker %s 後預期 HTTP 500，實際 %d：%s", how, r.status, r.body)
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
}
