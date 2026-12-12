// Package domainproxy 接入管理员已配置的网关。资源名称只由已校验的绑定 UUID 派生。
package domainproxy

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"edo/internal/model"
	"edo/internal/netguard"
	"edo/internal/secret"
)

type Config struct {
	Kind, HostID, ConfigDir, AdminURL, AdminKey, Email, DirectoryURL string
	TLS, IPv6                                                        bool
}

type Site struct {
	ID, Name, Upstream string
}

type Certificate struct {
	CertPEM, KeyPEM, AccountKey string
	ExpiresAt                   time.Time
}

var (
	errConfig   = errors.New("请检查网关接入配置")
	errSite     = errors.New("应用域名或上游地址无效")
	errTLS      = errors.New("请检查证书邮箱和签发机构地址")
	errCert     = errors.New("证书已失效或与域名不匹配")
	ErrConflict = errors.New("网关已有冲突配置或托管资源已被修改，请管理员核对")
	errApply    = errors.New("网关配置未能生效，请检查网关连接和权限")
	errRemove   = errors.New("网关资源清理未完成，请检查网关连接和权限")
	label       = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	directory   = regexp.MustCompile(`^/[a-zA-Z0-9._/-]+$`)
)

func validName(name string) bool {
	if len(name) > 253 || name == "" {
		return false
	}
	for part := range strings.SplitSeq(name, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

func validURL(raw string, rootOnly, httpsOnly bool) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Scheme != "https" && (httpsOnly || u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#%") || strings.HasSuffix(u.Host, ":") || rootOnly && u.Path != "" && u.Path != "/" {
		return nil, false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return nil, false
		}
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if !ip.Unmap().IsGlobalUnicast() || ip.Zone() != "" {
			return nil, false
		}
	} else if !validName(u.Hostname()) || strings.EqualFold(u.Hostname(), "localhost") || strings.ContainsAny(u.Host, "[]") {
		return nil, false
	}
	return u, true
}

func Validate(c Config) error {
	valid := false
	switch c.Kind {
	case "nginx":
		valid = c.HostID != "" && len(c.ConfigDir) <= 512 && directory.MatchString(c.ConfigDir) && c.ConfigDir == path.Clean(c.ConfigDir) && c.ConfigDir != "/"
	case "apisix":
		_, ok := validURL(c.AdminURL, true, true)
		valid = ok && len(c.AdminKey) <= 4096 && strings.TrimSpace(c.AdminKey) != "" && !strings.ContainsAny(c.AdminKey, "\r\n\x00")
	}
	if !valid {
		slog.Warn("域名网关配置校验失败", "err", errConfig)
		return errConfig
	}
	return nil
}

func ValidateIssuer(email, directory string) error {
	addr, err := mail.ParseAddress(email)
	_, ok := validURL(directory, false, true)
	if err != nil || addr.Address != email || len(email) > 254 || directory != "" && !ok {
		slog.Warn("证书签发配置校验失败", "err", errTLS)
		return errTLS
	}
	return nil
}

func ValidateSite(s Site) error {
	id, err := uuid.Parse(s.ID)
	_, ok := validURL(s.Upstream, true, false)
	if err != nil || id == uuid.Nil || id.String() != s.ID || !validName(s.Name) || !strings.Contains(s.Name, ".") || s.Name != strings.ToLower(s.Name) || !ok {
		slog.Warn("应用域名配置校验失败", "err", errSite)
		return errSite
	}
	return nil
}

func validCertificate(cert *Certificate, name string) bool {
	if cert == nil {
		return false
	}
	pair, err := tls.X509KeyPair([]byte(cert.CertPEM), []byte(cert.KeyPEM))
	return err == nil && pair.Leaf != nil && time.Now().Before(pair.Leaf.NotAfter) && !time.Now().Before(pair.Leaf.NotBefore) && pair.Leaf.VerifyHostname(name) == nil
}

func Apply(ctx context.Context, c Config, s Site, cert *Certificate, host *model.Host, secrets *secret.Manager) error {
	return run(ctx, c, s, cert, host, secrets, false)
}

func Remove(ctx context.Context, c Config, s Site, host *model.Host, secrets *secret.Manager) error {
	return run(ctx, c, s, nil, host, secrets, true)
}

func run(ctx context.Context, c Config, s Site, cert *Certificate, host *model.Host, secrets *secret.Manager, remove bool) error {
	if err := Validate(c); err != nil {
		return err
	}
	if err := ValidateSite(s); err != nil {
		return err
	}
	if c.TLS && !remove && !validCertificate(cert, s.Name) {
		slog.ErrorContext(ctx, "校验域名证书失败", "site", s.ID, "err", errCert)
		return errCert
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var err error
	switch c.Kind {
	case "nginx":
		err = nginx(ctx, c, s, cert, host, secrets, remove)
	case "apisix":
		client := httpClient(true)
		defer client.CloseIdleConnections()
		err = apisix(ctx, client, c, s, cert, remove)
	}
	if err != nil {
		slog.ErrorContext(ctx, "更新应用域名网关失败", "kind", c.Kind, "site", s.ID, "remove", remove, "err", err)
		if errors.Is(err, ErrConflict) {
			return ErrConflict
		}
		if remove {
			return errRemove
		}
		return errApply
	}
	return nil
}

// 仅管理员配置的网关支持内网。ACME 服务端返回的链接也必须走公网 HTTPS。
func httpClient(gateway bool) *http.Client {
	d := &net.Dialer{Timeout: 8 * time.Second}
	dial := netguard.DialContext(d)
	if gateway {
		d.ControlContext = func(_ context.Context, _, addr string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(addr)
			if err != nil || !ap.Addr().Unmap().IsGlobalUnicast() {
				return netguard.ErrPrivateAddress
			}
			return nil
		}
		dial = d.DialContext
	}
	transport := &http.Transport{DialContext: dial, TLSHandshakeTimeout: 8 * time.Second, MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: 20 * time.Second}
	return &http.Client{Timeout: 25 * time.Second, Transport: secureTransport{transport}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type secureTransport struct{ *http.Transport }

func (t secureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.User != nil {
		return nil, errors.New("网关与签发机构必须使用 HTTPS")
	}
	return t.Transport.RoundTrip(r)
}
