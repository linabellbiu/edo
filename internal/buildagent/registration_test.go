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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAgentTokenAddresses(t *testing.T) {
	t.Setenv("EDO_AGENT_URL", "https://legacy.invalid/prefix/")
	h := newTestHub(t)
	addresses := Endpoints{Private: "http://lan.example:8080/", Public: "https://edo.example"}
	tokens, err := h.Mutate(t.Context(), project, "operator", "add", "", Update{Name: "dual", Capacity: 2, Enabled: new(true), Version: new(0), Endpoints: &addresses})
	if err != nil || len(tokens) != 2 || tokens[0].Network != "private" || tokens[1].Network != "public" || tokens[0].Token == tokens[1].Token {
		t.Fatal("签发内外网令牌失败", err)
	}
	view := h.View(project)
	if len(view.Nodes) != 1 || view.Endpoints.Private != "http://lan.example:8080" || view.Endpoints.Public != addresses.Public || h.View("other").Endpoints != (Endpoints{}) {
		t.Fatal("地址或项目隔离异常")
	}
	id := view.Nodes[0].ID
	data, _ := json.Marshal(h.cfg)
	for _, option := range tokens {
		a, err := parseToken(option.Token, slog.Default())
		if err != nil || a.base != option.URL+"/api/v1/build-agent/" || h.authenticate(option.Token) != id || bytes.Contains(data, []byte(option.Token)) {
			t.Fatal("地址、身份或密文存储错误")
		}
	}
	parts := strings.Split(tokens[0].Token, ".")
	parts[2] = strings.Split(tokens[1].Token, ".")[2]
	if h.authenticate(strings.Join(parts, ".")) != "" {
		t.Fatal("改写连接地址后仍然通过验证")
	}
	modify(t, h, "edit", id, Update{Name: "dual", Capacity: 2, Enabled: new(false)})
	modify(t, h, "remove", id, Update{})
	for _, v := range tokens {
		if h.authenticate(v.Token) != "" {
			t.Fatal("移除时应同步撤销两个令牌")
		}
	}
	one, err := issueTokens(id, &Endpoints{Public: "https://[2001:db8::1]:4443"})
	if err != nil || len(one) != 1 || one[0].Network != "public" {
		t.Fatal("仅公网地址应能接入")
	}
	for _, bad := range []string{"", "ftp://example.org", "http://", "http://user:pass@example.org", "http://host/path", "http://host?", "http://host#x", "http://host:0", "http://host:65536", "http://host:", "https://a\\b", "https://a\r\nb"} {
		if _, err := issueTokens(id, &Endpoints{Private: bad}); err == nil {
			t.Fatal("不应接受错误地址", bad)
		}
	}
	if _, err := issueTokens(id, &Endpoints{Private: "https://host", Public: "https://host/"}); err == nil {
		t.Fatal("两个地址不能相同")
	}
	for _, bad := range []string{"", tokens[0].Token + ".", strings.Replace(tokens[0].Token, ".v1.", ".v2.", 1), tokens[0].Token + "\r\nsecret"} {
		if _, err := parseToken(bad, slog.Default()); err == nil {
			t.Fatal("错误令牌不得回退到环境变量")
		}
	}
	legacy, _ := issueTokens(id, nil)
	a, err := parseToken(legacy[0].Token, slog.Default())
	if err != nil || a.base != "https://legacy.invalid/prefix/api/v1/build-agent/" {
		t.Fatal("旧令牌地址错误")
	}
}

func TestDockerHostAliasRevokedAcrossRestarts(t *testing.T) {
	h := newTestHub(t)
	public := "https://edo.example"
	ok := modify(t, h, "add", "", Update{Name: "node", Capacity: 1, Endpoints: &Endpoints{Public: public}})
	id := h.authenticate(ok)
	const old = "http://host.docker.internal:8080"
	for _, address := range []string{old, "https://HOST.DOCKER.INTERNAL./", "https://host。docker。internal"} {
		for _, pair := range []Endpoints{{Private: address, Public: public}, {Public: address}} {
			if tokens, err := issueTokens(id, &pair); err != ErrAddress || len(tokens) != 0 {
				t.Fatal("不应签发指向宿主机别名的令牌")
			}
		}
	}

	// 模拟升级前保存的双令牌，只拒绝绑定旧别名的那一枚。
	revoked := id + ".v1." + base64.RawURLEncoding.EncodeToString([]byte(old)) + "." + rand.Text() + rand.Text()
	h.cfg.Nodes[0].SecondHash = h.cfg.Nodes[0].Hash
	h.cfg.Nodes[0].Hash = tokenHash(revoked)
	h.cfg.Endpoints[project] = Endpoints{Private: old, Public: public}
	data, err := json.Marshal(h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.SaveBuildAgentConfig(t.Context(), uuid.NewString(), string(data), h.version); err != nil {
		t.Fatal(err)
	}
	again, err := New(t.Context(), h.service, slog.Default(), false)
	if err != nil {
		t.Fatal(err)
	}
	if again.View(project).Endpoints != (Endpoints{Public: public}) || again.authenticate(revoked) != "" || again.authenticate(ok) != id || id == "" {
		t.Fatal("重启后旧地址仍可用，或误伤了同一构建机的公网令牌")
	}
	t.Setenv("EDO_AGENT_URL", old)
	legacy, _ := issueTokens(id, nil)
	for _, token := range []string{revoked, legacy[0].Token} {
		if _, err := parseToken(token, slog.Default()); err == nil {
			t.Fatal("构建机不应连接已禁用的地址")
		}
	}
	lan, err := issueTokens(id, &Endpoints{Private: "http://192.168.1.10:8080"})
	if err != nil || len(lan) != 1 || lan[0].Network != "private" {
		t.Fatal("应保留普通内网入口", err)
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
			token := modify(t, h, "add", "", Update{Name: "internal", Capacity: 2, Endpoints: &Endpoints{Private: server.URL}})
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
				if _, err := io.WriteString(w, value); err != nil {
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
			if err != nil || string(saved) != token || !strings.Contains(out.String(), server.URL) {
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
	tokens, _ := issueTokens(uuid.NewString(), &Endpoints{Public: src.URL})
	a, err := parseToken(tokens[0].Token, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.post(context.Background(), "verify", "", nil); err == nil {
		t.Fatal("重定向应失败")
	}
}
