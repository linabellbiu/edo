package config

import (
	"strings"
	"testing"
)

func TestBuilderPoolsRejectSharedAndUntrustedEndpoints(t *testing.T) {
	const item = `{"project_id":"eed6602f-ee30-4817-bc76-6596614697be","host":"tcp://builder.example.org:2376","tls_cert_path":"/certs/remote","capacity":2}`
	other := strings.Replace(item, "eed6602f", "aed6602f", 1)
	cfg := validConfig()
	for name, value := range map[string]string{
		"项目标识":  strings.Replace(item, "eed6602f", "test", 1),
		"未指定并发": strings.Replace(item, "2}", "0}", 1),
		"未知字段":  strings.Replace(item, "capacity", "other", 1),
		"越界":    strings.Replace(item, "2}", "33}", 1),
		"明文":    strings.Replace(item, "/certs/remote", "", 1),
		"连接信息":  strings.Replace(item, "builder.example.org", "account@builder.example.org", 1),
		"默认端点":  strings.Replace(item, "builder.example.org", "docker-builder", 1),
		"默认证书":  strings.Replace(item, "/certs/remote", "/certs/client", 1),
		"端点复用":  item + "," + strings.Replace(strings.Replace(other, "/remote", "/other", 1), "builder.example.org", "BUILDER.EXAMPLE.ORG.", 1),
		"证书复用":  item + "," + strings.Replace(other, "builder.example.org", "other.example.org", 1),
	} {
		t.Run(name, func(t *testing.T) {
			cfg.Runtime.DockerBuilderPools = "[" + value + "]"
			if err := cfg.Validate(); err == nil || strings.Contains(err.Error(), "example.org") {
				t.Fatalf("校验未阻断或错误包含连接信息 %v", err)
			}
		})
	}
	t.Setenv("EDO_DOCKER_BUILDER_POOLS", "["+item+"]")
	cfg2, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := cfg2.Runtime.ProjectBuilders()
	if err != nil || len(entries) != 1 || entries[0].Capacity != 2 {
		t.Fatalf("配置没有载入 %v", err)
	}
}
