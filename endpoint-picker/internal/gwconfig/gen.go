// Package gwconfig 由 picker 的設定檔產出 agentgateway 1.7.0 standalone 的設定。
//
// 閘道用 validated 模式：picker 回的位址要對得上閘道設定的 workloads，否則 503。
// 兩份位址清單由這裡從同一份 picker 設定產出，不手寫第二份。
package gwconfig

import (
	"bytes"
	"fmt"
	"net"
	"strconv"

	"gopkg.in/yaml.v3"

	"github.com/is7and22/infra-kit/endpoint-picker/internal/config"
)

// Header 寫在產出檔的開頭。
const Header = "# 由 endpoint-picker gateway-config 產生，不要手改。\n" +
	"# 實例位址只改 picker 的設定檔，再重新產生這份。\n"

type workload struct {
	UID         string                       `yaml:"uid"`
	Name        string                       `yaml:"name"`
	Namespace   string                       `yaml:"namespace"`
	WorkloadIPs []string                     `yaml:"workloadIps"`
	Protocol    string                       `yaml:"protocol"`
	Services    map[string]map[string]uint16 `yaml:"services"`
}

type service struct {
	Name      string            `yaml:"name"`
	Namespace string            `yaml:"namespace"`
	Hostname  string            `yaml:"hostname"`
	VIPs      []string          `yaml:"vips"`
	Ports     map[string]uint16 `yaml:"ports"`
}

type pathMatch struct {
	PathPrefix string `yaml:"pathPrefix"`
}

type match struct {
	Path pathMatch `yaml:"path"`
}

type serviceRef struct {
	Name string `yaml:"name"`
	Port int    `yaml:"port"`
}

type endpointPicker struct {
	Host string `yaml:"host"`
}

type inferenceRouting struct {
	EndpointPicker  endpointPicker `yaml:"endpointPicker"`
	DestinationMode string         `yaml:"destinationMode"`
}

type policies struct {
	InferenceRouting inferenceRouting `yaml:"inferenceRouting"`
}

type backend struct {
	Service  serviceRef `yaml:"service"`
	Policies policies   `yaml:"policies"`
}

type timeout struct {
	RequestTimeout string `yaml:"requestTimeout"`
}

type routePolicies struct {
	Timeout timeout `yaml:"timeout"`
}

type route struct {
	Name     string         `yaml:"name"`
	Matches  []match        `yaml:"matches"`
	Policies *routePolicies `yaml:"policies,omitempty"`
	Backends []backend      `yaml:"backends"`
}

type listener struct {
	Name     string  `yaml:"name"`
	Protocol string  `yaml:"protocol"`
	Routes   []route `yaml:"routes"`
}

type bind struct {
	Port      int        `yaml:"port"`
	Listeners []listener `yaml:"listeners"`
}

type document struct {
	Workloads []workload `yaml:"workloads"`
	Services  []service  `yaml:"services"`
	Binds     []bind     `yaml:"binds"`
}

// Generate 產出一份 agentgateway 可直接載入的設定：
//   - workloads：每個生成式實例一筆（同主機的 8000、8001 各一筆），服務連接埠對到實例的連接埠
//   - services：一個邏輯服務
//   - binds：一條 route，路徑前綴進 picker
//
// 項目的閘道設定還有別的 route 時，把 workloads、services 整段併進去，
// route 的 backends 照這裡的寫。
func Generate(c config.Config) ([]byte, error) {
	// listen 是閘道連 picker 的位址。0.0.0.0 這類位址只能聽、不能連，閘道載入時不擋，請求時才 500
	if host, _, err := net.SplitHostPort(c.Listen); err != nil || net.ParseIP(host) == nil || net.ParseIP(host).IsUnspecified() {
		return nil, fmt.Errorf("listen %q 要是閘道連得到的 ip:port（例 127.0.0.1:9002），不能是 0.0.0.0", c.Listen)
	}
	g := c.Gateway
	svcKey := g.Namespace + "/" + g.Service
	svcPort := strconv.Itoa(g.ServicePort)
	doc := document{
		Services: []service{{
			Name: g.Service, Namespace: g.Namespace, Hostname: g.Service, VIPs: []string{},
			Ports: map[string]uint16{svcPort: uint16(g.ServicePort)},
		}},
		Binds: []bind{{
			Port: g.BindPort,
			Listeners: []listener{{
				Name: "default", Protocol: "HTTP",
				Routes: []route{{
					Name:    g.Service,
					Matches: []match{{Path: pathMatch{PathPrefix: g.PathPrefix}}},
					Backends: []backend{{
						Service: serviceRef{Name: svcKey, Port: g.ServicePort},
						Policies: policies{InferenceRouting: inferenceRouting{
							EndpointPicker:  endpointPicker{Host: c.Listen},
							DestinationMode: "validated",
						}},
					}},
				}},
			}},
		}},
	}
	if g.RequestTimeout > 0 {
		// agentgateway 的 requestTimeout 算到收到回應標頭為止，不含串流回應的 body
		doc.Binds[0].Listeners[0].Routes[0].Policies = &routePolicies{
			Timeout: timeout{RequestTimeout: g.RequestTimeout.String()},
		}
	}
	for _, in := range c.Instances {
		if in.Kind != config.Generative {
			continue
		}
		ip, port, err := net.SplitHostPort(in.Address)
		if err != nil {
			return nil, fmt.Errorf("instances 的 %q 不是 ip:port：%w", in.Address, err)
		}
		p, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return nil, fmt.Errorf("instances 的 %q 連接埠不對：%w", in.Address, err)
		}
		name := fmt.Sprintf("%s-gpu%d-%s", in.Host, in.GPU, port)
		doc.Workloads = append(doc.Workloads, workload{
			UID: g.Namespace + "/" + name, Name: name, Namespace: g.Namespace,
			WorkloadIPs: []string{ip}, Protocol: "TCP",
			Services: map[string]map[string]uint16{svcKey: {svcPort: uint16(p)}},
		})
	}
	var buf bytes.Buffer
	buf.WriteString(Header)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
