package gwconfig

import (
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/config"
)

func TestGenerateWorkloadsFromPickerConfig(t *testing.T) {
	c := config.Default()
	c.Instances = []config.Instance{
		{Address: "192.0.2.11:8000", Kind: config.Generative, Host: "gpu-a", GPU: 0},
		{Address: "192.0.2.11:8001", Kind: config.Generative, Host: "gpu-a", GPU: 1},
		{Address: "192.0.2.11:8002", Kind: config.Small, Host: "gpu-a", GPU: 1},
	}
	out, err := Generate(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), Header) {
		t.Fatal("少了開頭的說明")
	}
	var doc document
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Workloads) != 2 {
		t.Fatalf("小模型不進閘道清單，預期 2 筆 workload，實際 %d", len(doc.Workloads))
	}
	// 同一台主機的 8000、8001 各一筆，服務連接埠都是 8000，對到各自的連接埠
	ports := map[uint16]bool{}
	for _, w := range doc.Workloads {
		if len(w.WorkloadIPs) != 1 || w.WorkloadIPs[0] != "192.0.2.11" {
			t.Fatalf("workloadIps %v", w.WorkloadIPs)
		}
		ports[w.Services["default/chat"]["8000"]] = true
	}
	if !ports[8000] || !ports[8001] {
		t.Fatalf("連接埠對應 %v", ports)
	}
	ir := doc.Binds[0].Listeners[0].Routes[0].Backends[0].Policies.InferenceRouting
	if ir.EndpointPicker.Host != "127.0.0.1:9002" || ir.DestinationMode != "validated" {
		t.Fatalf("inferenceRouting %+v", ir)
	}
	if doc.Binds[0].Listeners[0].Routes[0].Policies != nil || strings.Contains(string(out), "timeout") {
		t.Fatalf("沒設 request_timeout 不應寫 timeout：\n%s", out)
	}
	// 連接埠鍵要是字串：agentgateway 寫回設定時，整數鍵會出 warning
	if !strings.Contains(string(out), `"8000": 8001`) {
		t.Fatalf("連接埠鍵沒加引號：\n%s", out)
	}
}

func TestGenerateRejectsUnspecifiedListen(t *testing.T) {
	c := config.Default()
	c.Instances = []config.Instance{{Address: "192.0.2.11:8000", Kind: config.Generative, Host: "gpu-a"}}
	for _, l := range []string{"0.0.0.0:9002", "[::]:9002", ":9002"} {
		c.Listen = l
		if _, err := Generate(c); err == nil {
			t.Errorf("listen %q 應報錯", l)
		}
	}
}

func TestGenerateRequestTimeout(t *testing.T) {
	c := config.Default()
	c.Instances = []config.Instance{{Address: "192.0.2.11:8000", Kind: config.Generative, Host: "gpu-a"}}
	c.Gateway.RequestTimeout = 90 * time.Second
	out, err := Generate(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "timeout:\n                requestTimeout: 1m30s\n") {
		t.Fatalf("路由應有 timeout.requestTimeout: 1m30s：\n%s", out)
	}
}
