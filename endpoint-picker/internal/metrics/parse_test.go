package metrics

import (
	"strings"
	"testing"
)

const sample = `# HELP vllm:num_requests_running Number of requests in model execution batches.
# TYPE vllm:num_requests_running gauge
vllm:num_requests_running{engine="0",model_name="m"} 3.0
vllm:num_requests_running{engine="1",model_name="m"} 2.0
vllm:num_requests_waiting{engine="0",model_name="a } b, c=\"d\""} 4.0 1700000000000
vllm:num_requests_waiting_by_reason{engine="0",model_name="m",reason="capacity"} 99
vllm:kv_cache_usage_perc 0.5
`

func TestSumAcrossEngines(t *testing.T) {
	got, err := Sum(strings.NewReader(sample), "vllm:num_requests_running", "vllm:num_requests_waiting", "vllm:kv_cache_usage_perc")
	if err != nil {
		t.Fatal(err)
	}
	if got["vllm:num_requests_running"] != 5 || got["vllm:num_requests_waiting"] != 4 || got["vllm:kv_cache_usage_perc"] != 0.5 {
		t.Fatalf("%v", got)
	}
}

// 指標改名時不能當成 0。
func TestMissingMetricIsError(t *testing.T) {
	_, err := Sum(strings.NewReader(sample), "vllm:num_requests_running", "vllm:gpu_cache_usage_perc")
	if err == nil || !strings.Contains(err.Error(), "vllm:gpu_cache_usage_perc") {
		t.Fatalf("預期缺指標報錯，實際 %v", err)
	}
}

func TestBadValueIsError(t *testing.T) {
	for _, body := range []string{"vllm:num_requests_running NaN\n", "vllm:num_requests_running abc\n", "vllm:num_requests_running{a=\"b\"}\n"} {
		if _, err := Sum(strings.NewReader(body), "vllm:num_requests_running"); err == nil {
			t.Errorf("%q 應報錯", body)
		}
	}
}

func TestPrefixNameNotConfused(t *testing.T) {
	// num_requests_waiting_by_reason 不能算進 num_requests_waiting
	got, err := Sum(strings.NewReader(sample), "vllm:num_requests_waiting")
	if err != nil {
		t.Fatal(err)
	}
	if got["vllm:num_requests_waiting"] != 4 {
		t.Fatalf("%v", got)
	}
}

// KV cache 用量是比例，多個 engine 取最大值，不加總（0.46 + 0.46 會誤判成超過 0.9）。
func TestRatioMetricTakesMax(t *testing.T) {
	body := `vllm:num_requests_running{engine="0"} 1
vllm:num_requests_running{engine="1"} 2
vllm:kv_cache_usage_perc{engine="0"} 0.46
vllm:kv_cache_usage_perc{engine="1"} 0.40
`
	got, err := Read(strings.NewReader(body), []string{"vllm:num_requests_running"}, []string{"vllm:kv_cache_usage_perc"})
	if err != nil {
		t.Fatal(err)
	}
	if got["vllm:num_requests_running"] != 3 || got["vllm:kv_cache_usage_perc"] != 0.46 {
		t.Fatalf("%v", got)
	}
	if _, err := Read(strings.NewReader(body), nil, []string{"vllm:gpu_cache_usage_perc"}); err == nil {
		t.Fatal("取最大值的指標缺漏也要報錯")
	}
}
