package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const minimal = `
instances:
  - {address: 192.0.2.11:8000, kind: generative, host: gpu-a, gpu: 0}
  - {address: 192.0.2.11:8002, kind: small, host: gpu-a, gpu: 1}
`

func TestDefaultsApply(t *testing.T) {
	c, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	if c.Poll.Interval != time.Second || c.Poll.FailureThreshold != 3 || c.Scoring.WaitingWeight != 2 ||
		c.Scoring.Cost.Small != 0.1 || c.Session.Tolerance != 3 || c.Listen != "127.0.0.1:9002" {
		t.Fatalf("預設值不對：%+v", c)
	}
}

func TestOverride(t *testing.T) {
	c, err := Parse([]byte(minimal + "poll: {interval: 2s, timeout: 1500ms}\nscoring: {neighbor_weight: 0.5}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Poll.Interval != 2*time.Second || c.Poll.Timeout != 1500*time.Millisecond || c.Scoring.NeighborWeight != 0.5 {
		t.Fatalf("覆寫沒生效：%+v", c)
	}
	if c.Scoring.WaitingWeight != 2 {
		t.Fatal("沒寫的欄位應保留預設值")
	}
}

// 拼錯欄位名時預設值會默默生效，所以要報錯。
func TestUnknownFieldRejected(t *testing.T) {
	_, err := Parse([]byte(minimal + "scoring: {neighbour_weight: 0}\n"))
	if err == nil || !strings.Contains(err.Error(), "neighbour_weight") {
		t.Fatalf("預期未知欄位報錯，實際 %v", err)
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]string{
		"主機名":             "instances:\n  - {address: gpu-a.example.org:8000, kind: generative, host: a, gpu: 0}\n",
		"重複位址":            minimal + "  - {address: 192.0.2.11:8000, kind: small, host: gpu-a, gpu: 0}\n",
		"沒有生成式":           "instances:\n  - {address: 192.0.2.11:8002, kind: small, host: a, gpu: 1}\n",
		"類別拼錯":            "instances:\n  - {address: 192.0.2.11:8000, kind: chat, host: a, gpu: 0}\n",
		"逾時超過間隔":          minimal + "poll: {interval: 1s, timeout: 2s}\n",
		"負的權重":            minimal + "scoring: {waiting_weight: -1}\n",
		"門檻超過 1":          minimal + "scoring: {kv_cache_threshold: 90}\n",
		"指標名稱是空的":         minimal + "metrics: {running: \"\"}\n",
		"閘道連接埠超出範圍":       minimal + "gateway: {bind_port: 70000}\n",
		"服務連接埠是 0":        minimal + "gateway: {service_port: 0}\n",
		"排隊門檻是負數":         minimal + "shedding: {waiting_threshold: -1}\n",
		"排隊門檻是 0":         minimal + "shedding: {waiting_threshold: 0}\n",
		"KV 門檻是 0":        minimal + "shedding: {kv_cache_threshold: 0}\n",
		"KV 門檻超過 1":       minimal + "shedding: {kv_cache_threshold: 95}\n",
		"Retry-After 是 0": minimal + "shedding: {retry_after: 0}\n",
		"對應表沒有標頭名":        minimal + "shedding: {source_priority: {batch: sheddable}}\n",
		"對應的優先序拼錯":        minimal + "shedding: {source_header: x-caller, source_priority: {batch: low}}\n",
		"逾時是負的":           minimal + "gateway: {request_timeout: -1s}\n",
		"全部摘除的做法拼錯":       minimal + "fallback: {when_all_removed: roundrobin}\n",
		"全部摘除的做法是空的":      minimal + "fallback: {when_all_removed: \"\"}\n",
	}
	for name, y := range cases {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s：預期報錯", name)
		}
	}
}

// 門檻沒寫就不判斷飽和；寫了就啟用。
func TestSheddingDefaultsOffAndZeroIsSet(t *testing.T) {
	c, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	if c.Shedding.Enabled() || c.Shedding.RetryAfter != 1 || c.Gateway.RequestTimeout != 0 {
		t.Fatalf("預設應關閉、Retry-After 1、不設逾時：%+v %+v", c.Shedding, c.Gateway)
	}
	if c.Fallback.WhenAllRemoved != Reject {
		t.Fatalf("fallback.when_all_removed 預設應是 reject，實際 %q", c.Fallback.WhenAllRemoved)
	}
	c, err = Parse([]byte(minimal + "shedding: {waiting_threshold: 1, source_header: x-caller, source_priority: {batch: Sheddable}}\ngateway: {request_timeout: 10m}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Shedding.Enabled() || *c.Shedding.WaitingThreshold != 1 || c.Shedding.KVCacheThreshold != nil ||
		c.Gateway.RequestTimeout != 10*time.Minute {
		t.Fatalf("shedding %+v，gateway %+v", c.Shedding, c.Gateway)
	}
}

// README 的範例設定要能載入。
func TestExampleConfigLoads(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	p := filepath.Join(filepath.Dir(file), "..", "..", "picker.example.yaml")
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Instances) != 15 {
		t.Fatalf("範例應有 15 個實例，實際 %d", len(c.Instances))
	}
}
