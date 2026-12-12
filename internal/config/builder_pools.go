package config

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// 每个项目只使用明确分配的专用 Docker 构建器。连接参数只来自后端启动配置。
type ProjectBuilder struct {
	ProjectID   string `json:"project_id"`
	Host        string `json:"host"`
	TLSCertPath string `json:"tls_cert_path"`
	Capacity    int    `json:"capacity"`
}

var errBuilderPoolConfig = errors.New("项目构建器配置无效，请检查项目、端点、证书和并发数")

func (r Runtime) ProjectBuilders() ([]ProjectBuilder, error) {
	value := strings.TrimSpace(r.DockerBuilderPools)
	if value == "" {
		return nil, nil
	}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.DisallowUnknownFields()
	var entries []ProjectBuilder
	if decoder.Decode(&entries) != nil || decoder.Decode(new(any)) != io.EOF || entries == nil || len(entries) > 128 {
		return nil, errBuilderPoolConfig
	}
	defaultHost := strings.TrimSpace(r.DockerBuilderHost)
	if defaultHost == "" {
		defaultHost = strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	}
	used := map[string]bool{builderEndpointKey(defaultHost): true}
	certs := map[string]bool{}
	if r.DockerBuilderTLSCertPath != "" {
		certs[filepath.Clean(r.DockerBuilderTLSCertPath)] = true
	}
	for i := range entries {
		entry := &entries[i]
		id, err := uuid.Parse(entry.ProjectID)
		entry.Host, entry.TLSCertPath = strings.TrimSpace(entry.Host), strings.TrimSpace(entry.TLSCertPath)
		key := builderEndpointKey(entry.Host)
		if err != nil || id == uuid.Nil || entry.ProjectID != id.String() || entry.Capacity < 1 || entry.Capacity > 32 ||
			!validDockerBuilderRuntime(entry.Host, entry.TLSCertPath) || key == "" || used[key] {
			return nil, errBuilderPoolConfig
		}
		used[key] = true
		if entry.TLSCertPath != "" {
			entry.TLSCertPath = filepath.Clean(entry.TLSCertPath)
			if certs[entry.TLSCertPath] || entry.TLSCertPath == "/" {
				return nil, errBuilderPoolConfig
			}
			certs[entry.TLSCertPath] = true
		}
	}
	return entries, nil
}

func builderEndpointKey(host string) string {
	if host == "" {
		return "unix:///var/run/docker.sock"
	}
	parsed, err := url.Parse(host)
	if err != nil {
		return ""
	}
	switch parsed.Scheme {
	case "unix":
		path := filepath.Clean(parsed.Path)
		if path == "/" || !filepath.IsAbs(path) || path != parsed.Path || parsed.RawPath != "" {
			return ""
		}
		return "unix://" + path
	case "tcp":
		port, err := strconv.ParseUint(parsed.Port(), 10, 16)
		name := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
		if name == "" || err != nil || port == 0 {
			return ""
		}
		return "tcp://" + name + ":" + strconv.FormatUint(port, 10)
	}
	return ""
}
