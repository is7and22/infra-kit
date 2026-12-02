// Package metrics 解析 Prometheus 文字格式，只取 picker 要的幾個指標。
package metrics

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// Sum 讀 Prometheus 文字格式，回傳 names 裡每個指標所有標籤組合的總和。
// vLLM 開多個 engine（data parallel）時同一個指標有多列，要加總。
// names 裡有任何一個指標完全沒出現就回錯：指標改名時若當成 0，
// 所有實例都像閒置，請求平均分，不會有錯誤訊息。
func Sum(r io.Reader, names ...string) (map[string]float64, error) {
	return Read(r, names, nil)
}

// Read 同 Sum，但 maxNames 裡的指標取各列的最大值而不加總。
// 比例型的指標（KV cache 用量 0 到 1）多個 engine 加總會超過 1。
func Read(r io.Reader, sumNames, maxNames []string) (map[string]float64, error) {
	names := append(append([]string(nil), sumNames...), maxNames...)
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	isMax := make(map[string]bool, len(maxNames))
	for _, n := range maxNames {
		isMax[n] = true
	}
	out := make(map[string]float64, len(names))
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		name, rest := splitName(line)
		if !want[name] {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return nil, fmt.Errorf("指標 %s 沒有值：%q", name, line)
		}
		v, err := strconv.ParseFloat(fields[0], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("指標 %s 的值讀不懂：%q", name, line)
		}
		if prev, seen := out[name]; isMax[name] && seen {
			out[name] = math.Max(prev, v)
		} else {
			out[name] += v
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	var missing []string
	for _, n := range names {
		if _, ok := out[n]; !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("/metrics 沒有預期的指標：%s", strings.Join(missing, ", "))
	}
	return out, nil
}

// splitName 把一行拆成指標名稱與名稱之後的部分（跳過標籤）。
func splitName(line string) (string, string) {
	i := strings.IndexAny(line, "{ \t")
	if i < 0 {
		return line, ""
	}
	name := line[:i]
	rest := line[i:]
	if rest[0] == '{' {
		// 標籤值可能含 } 或空白，要跳過引號內的字元
		inQuote, escaped := false, false
		for j := 1; j < len(rest); j++ {
			c := rest[j]
			switch {
			case escaped:
				escaped = false
			case c == '\\' && inQuote:
				escaped = true
			case c == '"':
				inQuote = !inQuote
			case c == '}' && !inQuote:
				return name, rest[j+1:]
			}
		}
		return name, ""
	}
	return name, rest
}
