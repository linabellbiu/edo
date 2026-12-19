package domainproxy

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/libdns/libdns"
	"golang.org/x/crypto/acme"
)

type RecordProvider interface {
	libdns.RecordGetter
	libdns.RecordAppender
	libdns.RecordDeleter
}

var (
	errIssue            = errors.New("签发证书失败，请检查签发机构及域名验证配置")
	ErrChallenge        = errors.New("未查到本次证书验证记录，请检查 DNS 传播和解析器缓存")
	ErrChallengeCleanup = errors.New("证书验证记录未能安全清理，请核对托管状态")
)

func generateKey() (*ecdsa.PrivateKey, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", err
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), nil
}

// NewAccountKey 每个签发机构账户只需生成一次，调用方须在下单前加密持久化。
func NewAccountKey() (string, error) {
	_, encoded, err := generateKey()
	if err != nil {
		slog.Error("生成签发机构账户密钥失败", "err", err)
		return "", errIssue
	}
	return encoded, nil
}

type txtLookup func(context.Context, string) ([]string, error)

type Issuer struct {
	lookups      []txtLookup
	initialDelay time.Duration
}

func NewIssuer(servers ...netip.AddrPort) Issuer {
	// 厂商写入成功时权威服务器可能还没同步，立即查询会让所有递归解析器缓存 NXDOMAIN。
	issuer := Issuer{initialDelay: 12 * time.Second}
	for _, server := range servers {
		resolver := &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, network, server.String())
			},
		}
		issuer.lookups = append(issuer.lookups, resolver.LookupTXT)
	}
	return issuer
}

// 只向管理员指定的解析器查询，未配置时沿用系统解析器。某个解析器仍缓存
// NXDOMAIN 或上次的 TXT 时，其他解析器返回本次验证值即可交给签发机构验证。
func (i Issuer) checkTXT(ctx context.Context, fqdn, proof string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	lookups := i.lookups
	if len(lookups) == 0 {
		lookups = []txtLookup{net.DefaultResolver.LookupTXT}
	}
	results := make(chan error, len(lookups))
	for _, lookup := range lookups {
		go func() {
			values, err := lookup(ctx, fqdn)
			if err == nil && !slices.Contains(values, proof) {
				err = ErrChallenge
			}
			results <- err
		}()
	}
	var failures error
	for range lookups {
		select {
		case err := <-results:
			if err == nil {
				return ctx.Err()
			}
			failures = errors.Join(failures, err)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return failures
}

func (i Issuer) Issue(ctx context.Context, c Config, name, zone string, dns RecordProvider, accountKey string) (*Certificate, error) {
	if err := ValidateIssuer(c.Email, c.DirectoryURL); err != nil {
		return nil, err
	}
	zone = strings.TrimSuffix(strings.ToLower(zone), ".")
	name = strings.ToLower(name)
	base := strings.TrimPrefix(name, "*.")
	if !c.TLS || dns == nil || accountKey == "" || !validName(base) || !validName(zone) || len("_acme-challenge."+base) > 253 || (base != zone && !strings.HasSuffix(base, "."+zone)) {
		slog.WarnContext(ctx, "证书申请范围无效", "err", errIssue)
		return nil, errIssue
	}
	client := httpClient(false)
	defer client.CloseIdleConnections()
	a := &acme.Client{DirectoryURL: c.DirectoryURL, HTTPClient: client}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	cert, err := i.issue(ctx, a, c.Email, name, zone+".", dns, accountKey)
	if err != nil {
		// 厂商响应和 ACME 的 problem detail 可能包含敏感内容，仅记录操作和错误类型。
		slog.ErrorContext(ctx, "申请应用域名证书失败", "domain", name, "err", diagnose(err))
		for _, safe := range []error{ErrConflict, ErrChallengeCleanup, ErrChallenge} {
			if errors.Is(err, safe) {
				return nil, safe
			}
		}
		return nil, errIssue
	}
	return cert, nil
}

// 阶段错误只在内部流转，禁止记录或返回厂商提供的原始响应。
type issueFailure struct {
	step string
	err  error
}

func (f *issueFailure) Error() string { return f.step }
func (f *issueFailure) Unwrap() error { return f.err }
func diagnose(err error) string {
	step := "ACME"
	if f, ok := errors.AsType[*issueFailure](err); ok {
		step = f.step
		err = f.err
	}
	if issue, ok := errors.AsType[*acme.Error](err); ok {
		return fmt.Sprintf("%s HTTP %d", step, issue.StatusCode)
	}
	return fmt.Sprintf("%s (%T)", step, err)
}

func (i Issuer) issue(ctx context.Context, a *acme.Client, email, name, zone string, dns RecordProvider, accountKey string) (*Certificate, error) {
	block, rest := pem.Decode([]byte(accountKey))
	if block == nil || block.Type != "EC PRIVATE KEY" || len(bytes.TrimSpace(rest)) > 0 {
		return nil, errIssue
	}
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		return nil, &issueFailure{"解析账户密钥", err}
	}
	a.Key = key
	_, err = a.Register(ctx, &acme.Account{Contact: []string{"mailto:" + email}}, acme.AcceptTOS)
	if err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, &issueFailure{"注册账户", err}
	}
	order, err := a.AuthorizeOrder(ctx, acme.DomainIDs(name))
	if err != nil {
		return nil, &issueFailure{"创建订单", err}
	}
	if len(order.AuthzURLs) != 1 {
		return nil, errIssue
	}
	auth, err := a.GetAuthorization(ctx, order.AuthzURLs[0])
	if err != nil {
		return nil, &issueFailure{"读取验证要求", err}
	}
	// RFC 8555 §7.1.4 的通配授权返回基础域名及独立的 wildcard 标志。
	base, wildcard := strings.CutPrefix(name, "*.")
	if auth.Identifier.Type != "dns" || auth.Identifier.Value != base || auth.Wildcard != wildcard {
		return nil, errIssue
	}
	if auth.Status != acme.StatusValid {
		if auth.Status != acme.StatusPending {
			return nil, errIssue
		}
		index := slices.IndexFunc(auth.Challenges, func(ch *acme.Challenge) bool { return ch != nil && ch.Type == "dns-01" })
		if index < 0 {
			return nil, errIssue
		}
		if err = i.validateDNS(ctx, a, dns, base, zone, auth.URI, auth.Challenges[index]); err != nil {
			return nil, err
		}
	}
	ready, err := a.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, &issueFailure{"等待签发", err}
	}
	siteKey, sitePEM, err := generateKey()
	if err != nil {
		return nil, &issueFailure{"生成站点密钥", err}
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{name}}, siteKey)
	if err != nil {
		return nil, &issueFailure{"创建证书请求", err}
	}
	chain, _, err := a.CreateOrderCert(ctx, ready.FinalizeURL, csr, true)
	if err != nil {
		return nil, &issueFailure{"签发证书", err}
	}
	if len(chain) == 0 {
		return nil, errCert
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil || !slices.Equal(leaf.DNSNames, []string{name}) {
		return nil, errCert
	}
	var out bytes.Buffer
	for _, der := range chain {
		if err = pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, errCert
		}
	}
	cert := &Certificate{KeyPEM: sitePEM, CertPEM: out.String(), AccountKey: accountKey, ExpiresAt: leaf.NotAfter.UTC()}
	if !validCertificate(cert, name) {
		return nil, errCert
	}
	return cert, nil
}

func (i Issuer) validateDNS(ctx context.Context, a *acme.Client, dns RecordProvider, name, zone, authURL string, ch *acme.Challenge) (result error) {
	proof, err := a.DNS01ChallengeRecord(ch.Token)
	if err != nil {
		return &issueFailure{"创建验证值", err}
	}
	fqdn := "_acme-challenge." + name + "."
	record := libdns.TXT{Name: libdns.RelativeName(fqdn, zone), TTL: time.Minute, Text: proof}
	existing, err := dns.GetRecords(ctx, zone)
	if err != nil {
		return &issueFailure{"核对验证记录", err}
	}
	for _, item := range existing {
		if sameName(item, record.Name, zone) {
			return ErrConflict
		}
	}
	defer func() {
		// 写入响应超时也可能已经生效。使用独立超时回读，只清理本次验证值。
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
		defer cancel()
		if err := cleanupTXT(clean, dns, zone, record); err != nil {
			slog.ErrorContext(clean, "清理证书验证记录失败", "domain", name, "err", diagnose(err))
			result = errors.Join(result, ErrChallengeCleanup)
		}
	}()
	if _, err = dns.AppendRecords(ctx, zone, []libdns.Record{record}); err != nil {
		return &issueFailure{"创建验证记录", err}
	}
	wait, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	select {
	case <-wait.Done():
		return &issueFailure{"等待验证记录同步", wait.Err()}
	case <-time.After(i.initialDelay):
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	var lastErr error
	for {
		err := i.checkTXT(wait, fqdn, proof)
		if err == nil {
			break
		}
		if wait.Err() == nil || lastErr == nil {
			lastErr = err
		}
		select {
		case <-wait.Done():
			slog.WarnContext(ctx, "等待证书验证记录生效失败", "domain", name, "custom_resolvers", len(i.lookups), "err", lastErr)
			return &issueFailure{"等待验证记录生效", ErrChallenge}
		case <-tick.C:
		}
	}
	if _, err = a.Accept(ctx, ch); err != nil {
		return &issueFailure{"提交域名验证", err}
	}
	if _, err = a.WaitAuthorization(ctx, authURL); err != nil {
		return &issueFailure{"检查验证结果", err}
	}
	return nil
}

func sameName(item libdns.Record, name, zone string) bool {
	n := strings.ToLower(item.RR().Name)
	return n == name || strings.TrimSuffix(n, ".") == strings.TrimSuffix(libdns.AbsoluteName(name, zone), ".")
}

func cleanupTXT(ctx context.Context, dns RecordProvider, zone string, record libdns.TXT) error {
	list, err := dns.GetRecords(ctx, zone)
	if err != nil {
		return &issueFailure{"清理前核对验证记录", err}
	}
	var found libdns.Record
	for _, item := range list {
		if !sameName(item, record.Name, zone) {
			continue
		}
		rr := item.RR()
		if found != nil || rr.Type != "TXT" || (rr.Data != record.Text && rr.Data != "\""+record.Text+"\"") {
			return ErrConflict
		}
		found = item
	}
	if found == nil {
		return nil
	}
	if _, err = dns.DeleteRecords(ctx, zone, []libdns.Record{found}); err != nil {
		return &issueFailure{"删除验证记录", err}
	}
	return nil
}
