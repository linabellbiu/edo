package buildagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAgentTokenNetwork(t *testing.T) {
	t.Setenv("EDO_AGENT_URL", "https://legacy.invalid/prefix/")
	h := newTestHub(t)
	token := modify(t, h, "add", "", Update{Name: "local", Capacity: 2})
	view := h.View(project)
	if len(view.Nodes) != 1 || view.Nodes[0].Network != "private" || len(h.View("other").Nodes) != 0 {
		t.Fatal("默认范围或项目隔离异常")
	}
	id := view.Nodes[0].ID
	if !strings.HasPrefix(token, id+".v2.private.") || h.authenticate(token) != id || h.authenticate(strings.Replace(token, ".private.", ".public.", 1)) != "" {
		t.Fatal("令牌类型必须参与认证")
	}
	data, _ := json.Marshal(h.cfg)
	if bytes.Contains(data, []byte(token)) || bytes.Contains(data, []byte("endpoints")) || bytes.Contains(data, []byte("second_hash")) {
		t.Fatal("不应保存地址、第二枚摘要或明文令牌")
	}
	if _, err := h.Mutate(t.Context(), project, uuid.NewString(), "edit", id, Update{Name: "local", Network: publicNetwork, Capacity: 2, Version: &view.Version, Enabled: new(true)}); err != ErrNetwork {
		t.Fatal("不应通过编辑扩大令牌范围", err)
	}
	modify(t, h, "edit", id, Update{Name: "local", Capacity: 2, Enabled: new(false)})
	if h.View(project).Nodes[0].Network != "private" {
		t.Fatal("编辑丢失令牌范围")
	}
	modify(t, h, "remove", id, Update{})
	if h.authenticate(token) != "" {
		t.Fatal("移除构建机应撤销令牌")
	}
	for _, bad := range []string{"", "ftp://example.org", "http://", "http://user:pass@example.org", "http://host/path", "http://host?", "http://host#x", "http://host:0", "http://host:65536", "http://host:", "https://a\\b", "https://a\r\nb", "http://host.docker.internal:8080", "https://HOST.DOCKER.INTERNAL./", "https://host。docker。internal"} {
		if _, err := parseToken(token, bad, slog.Default()); err == nil {
			t.Fatal("不应接受错误地址", bad)
		}
	}
	for _, bad := range []string{"", token + ".", strings.Replace(token, ".v2.", ".v3.", 1), strings.Replace(token, ".private.", ".any.", 1), token + "\r\nsecret"} {
		if _, err := parseToken(bad, "https://edo.lan", slog.Default()); err == nil {
			t.Fatal("错误令牌不得回退到环境变量")
		}
	}
}

func TestScopedControlConnections(t *testing.T) {
	for _, scope := range []string{privateNetwork, publicNetwork} {
		token := issueToken(uuid.NewString(), scope)
		a, err := parseToken(token.Token, "https://control.example", slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		tr := a.client.Transport.(*http.Transport)
		if tr.Proxy != nil || tr.DialContext == nil || tr.DialTLSContext != nil {
			t.Fatal("不能经代理或自定义 TLS 拨号绕过范围检查")
		}
		dial := scopedDialer(scope, slog.Default())
		for _, tc := range []struct {
			ip              string
			private, public bool
		}{
			{"192.168.1.10", true, false}, {"10.0.0.1", true, false}, {"172.16.0.2", true, false}, {"172.31.255.254", true, false},
			{"127.0.0.1", true, false}, {"fd12::1", true, false}, {"::ffff:192.168.1.8", true, false},
			{"172.32.0.1", false, true}, {"203.0.113.1", false, true}, {"::ffff:203.0.113.1", false, true}, {"2001:db8::1", false, true},
			{"0.0.0.0", false, false}, {"169.254.1.2", false, false}, {"ff02::1", false, false},
		} {
			// 模拟同一域名连续解析到不同 IP。检查系统拨号前的目标，测试不向外发包。
			endpoint := net.JoinHostPort(tc.ip, "443")
			want := scope == privateNetwork && tc.private || scope == publicNetwork && tc.public
			if err := dial.ControlContext(t.Context(), "tcp", endpoint, nil); (err == nil) != want {
				t.Fatal("解析后的地址限制异常", scope, tc.ip, err)
			}
			if _, err := parseToken(token.Token, "https://"+endpoint, slog.Default()); (err == nil) != want {
				t.Fatal("直连地址限制异常", scope, tc.ip, err)
			}
		}
	}
}

func TestDockerHostAliasRevokedAcrossRestarts(t *testing.T) {
	h := newTestHub(t)
	id := uuid.NewString()
	old := func(addr string) string {
		return id + ".v1." + base64.RawURLEncoding.EncodeToString([]byte(addr)) + "." + rand.Text() + rand.Text()
	}
	revoked, ok := old("http://host.docker.internal:8080"), old("https://edo.example")
	h.cfg.Nodes = []registration{{Node: Node{ID: id, Capacity: 1, Name: "old"}, Project: project, Hash: tokenHash(revoked), SecondHash: tokenHash(ok)}}
	data, err := json.Marshal(h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.service.SaveBuildAgentConfig(t.Context(), uuid.NewString(), string(data), h.version); err != nil {
		t.Fatal(err)
	}
	again, err := New(t.Context(), h.service, slog.Default(), false)
	if err != nil {
		t.Fatal(err)
	}
	if again.authenticate(revoked) != "" || again.authenticate(ok) != id {
		t.Fatal("重启后旧别名仍可用或误伤其他令牌")
	}
	legacy := id + "." + rand.Text() + rand.Text()
	t.Setenv("EDO_AGENT_URL", "http://host.docker.internal")
	for _, token := range []string{revoked, legacy} {
		if _, err := parseToken(token, "", slog.Default()); err == nil {
			t.Fatal("旧版构建机也不能使用宿主机别名")
		}
	}
	t.Setenv("EDO_AGENT_URL", "https://legacy.invalid/prefix/")
	for token, want := range map[string]string{legacy: "https://legacy.invalid/prefix/", ok: "https://edo.example/"} {
		a, err := parseToken(token, "", slog.Default())
		if err != nil || a.base != want+"api/v1/build-agent/" {
			t.Fatal("已保存的旧登记启动失败", err)
		}
		if _, err := parseToken(token, "http://192.168.1.2", slog.Default()); err == nil {
			t.Fatal("新登记不能使用旧令牌")
		}
	}
}
func TestAgentRegistration(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "http", true: "https"}[secure], func(t *testing.T) {
			h := newTestHub(t)
			server := httptest.NewUnstartedServer(h)
			if secure {
				server.StartTLS()
			} else {
				server.Start()
			}
			defer server.Close()
			token := modify(t, h, "add", "", Update{Name: "internal", Capacity: 2, Network: privateNetwork})
			file := filepath.Join(t.TempDir(), "token")
			t.Setenv("EDO_AGENT_URL", "")
			t.Setenv("EDO_AGENT_TOKEN_FILE", file)
			var out bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&out, nil))
			register := func(value string, ensure bool) error {
				t.Helper()
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				if _, err := io.WriteString(w, server.URL+"\n"+value); err != nil {
					t.Fatal(err)
				}
				w.Close()
				return Register(t.Context(), logger, r, &out, ensure)
			}
			if secure {
				if register(token, false) == nil {
					t.Fatal("不应跳过证书验证")
				}
				roots := x509.NewCertPool()
				roots.AddCert(server.Certificate())
				old := http.DefaultTransport
				transport := old.(*http.Transport).Clone()
				transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
				http.DefaultTransport = transport
				t.Cleanup(func() { transport.CloseIdleConnections(); http.DefaultTransport = old })
			}
			if register("", true) == nil || register("invalid\n", false) == nil {
				t.Fatal("空或无效令牌不应登记成功")
			}
			if err := register(token+"\r\n", true); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("令牌权限错误")
			}
			saved, err := os.ReadFile(file)
			if err != nil || string(saved) != token+"\n"+server.URL || !strings.Contains(out.String(), server.URL) {
				t.Fatal("未显示或未保存所选令牌")
			}
			if h.View(project).Nodes[0].Online {
				t.Fatal("只验证令牌不应写入心跳")
			}
			if err := register("", true); err != nil {
				t.Fatal("重启不应再次输入", err)
			}
			other := token[:strings.LastIndex(token, ".")+1] + rand.Text() + rand.Text()
			if register(other, false) == nil {
				t.Fatal("同 ID 错误凭据不应通过验证")
			}
			a, err := loadAgent(file, logger)
			if err != nil || a.token != token || outContainsToken(&out, token, other) {
				t.Fatal("令牌被覆盖或进入输出")
			}
			if strings.Contains(out.String(), "明文传输") == secure {
				t.Fatal("HTTP 风险提示异常")
			}
			id := h.authenticate(token)
			modify(t, h, "edit", id, Update{Name: "internal", Capacity: 2, Enabled: new(false)})
			modify(t, h, "remove", id, Update{})
			if register(token, false) == nil {
				t.Fatal("移除构建机后旧令牌仍有效")
			}
		})
	}
}

func outContainsToken(out *bytes.Buffer, tokens ...string) bool {
	for _, token := range tokens {
		parts := strings.Split(token, ".")
		if strings.Contains(out.String(), parts[len(parts)-1]) {
			return true
		}
	}
	return false
}

func TestAgentVerifyNeverFollowsRedirect(t *testing.T) {
	dst := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("不应跟随重定向") }))
	defer dst.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dst.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	token := issueToken(uuid.NewString(), privateNetwork)
	a, err := parseToken(token.Token, src.URL, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.post(context.Background(), "verify", "", nil); err == nil {
		t.Fatal("重定向应失败")
	}
}
