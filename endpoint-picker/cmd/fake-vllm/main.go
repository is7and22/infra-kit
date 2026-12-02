// fake-vllm 是端到端測試用的假 vLLM，不給項目部署。
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/fakevllm"
)

func main() {
	listen := flag.String("listen", "0.0.0.0:8000", "監聽位址")
	name := flag.String("name", "fake", "實例名，寫在每一塊 SSE 裡")
	chunks := flag.Int("chunks", 8, "SSE 塊數")
	interval := flag.Duration("interval", 50*time.Millisecond, "塊與塊的間隔")
	flag.Parse()
	s := fakevllm.New(*name, *chunks, *interval)
	log.Printf("fake-vllm %s 聽 %s", *name, *listen)
	log.Fatal(http.ListenAndServe(*listen, s))
}
