package domainproxy

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/libdns/libdns"
	"golang.org/x/crypto/acme"
	"golang.org/x/net/dns/dnsmessage"
)

type challengeDNS struct {
	rows            []libdns.Record
	writes, deletes int
	afterWrite      error
}

func (d *challengeDNS) GetRecords(ctx context.Context, zone string) ([]libdns.Record, error) {
	if zone != "example.test." {
		return nil, errors.New("错误的解析区域")
	}
	return slices.Clone(d.rows), ctx.Err()
}
func (d *challengeDNS) AppendRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	if zone != "example.test." || len(records) != 1 || records[0].RR().Name != "_acme-challenge.demo" || records[0].RR().Type != "TXT" {
		return nil, errors.New("未使用子域相对名称")
	}
	d.writes++
	d.rows = append(d.rows, records...)
	if d.afterWrite != nil {
		return nil, d.afterWrite
	}
	return records, ctx.Err()
}
func (d *challengeDNS) DeleteRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	if zone != "example.test." || len(records) != 1 || records[0].RR().Name != "_acme-challenge.demo" {
		return nil, errors.New("错误清理其他记录")
	}
	d.deletes++
	d.rows = slices.DeleteFunc(d.rows, func(r libdns.Record) bool { return r.RR().Data == records[0].RR().Data })
	return records, ctx.Err()
}

func TestACMEOrdersAndRenewal(t *testing.T) {
	for _, name := range []string{"demo.example.test", "*.demo.example.test"} {
		t.Run(name, func(t *testing.T) { testACMEOrder(t, name) })
	}
}

func testACMEOrder(t *testing.T, name string) {
	baseName, wildcard := strings.CutPrefix(name, "*.")
	var mu sync.Mutex
	var der []byte
	var account, validated bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		base := "https://" + r.Host
		w.Header().Set("Replay-Nonce", "nonce")
		write := func(data any) {
			if err := json.NewEncoder(w).Encode(data); err != nil {
				t.Error(err)
			}
		}
		switch r.URL.Path {
		case "/directory":
			write(map[string]string{"newAccount": base + "/account", "newOrder": base + "/order", "newNonce": base + "/nonce"})
		case "/nonce":
			w.WriteHeader(http.StatusNoContent)
		case "/account":
			w.Header().Set("Location", base+"/acct/id")
			if !account {
				w.WriteHeader(http.StatusCreated)
			}
			account = true
			write(map[string]string{"status": "valid"})
		case "/order":
			validated = false
			w.Header().Set("Location", base+"/orders/id")
			w.WriteHeader(http.StatusCreated)
			write(map[string]any{"status": "pending", "authorizations": []string{base + "/authz"}, "finalize": base + "/finalize"})
		case "/authz":
			status := "pending"
			if validated {
				status = "valid"
			}
			write(map[string]any{"status": status, "identifier": map[string]string{"type": "dns", "value": baseName}, "wildcard": wildcard, "challenges": []map[string]string{{"type": "dns-01", "url": base + "/accept", "token": "challenge"}}})
		case "/accept":
			validated = true
			write(map[string]string{"status": "valid", "type": "dns-01", "url": base + "/accept", "token": "challenge"})
		case "/orders/id":
			if !validated {
				t.Error("未经 DNS 验证就尝试签发")
			}
			write(map[string]string{"status": "ready", "finalize": base + "/finalize"})
		case "/finalize":
			var jws struct{ Payload string }
			var payload struct{ CSR string }
			if err := json.NewDecoder(r.Body).Decode(&jws); err != nil {
				t.Error(err)
				return
			}
			raw, err := base64.RawURLEncoding.DecodeString(jws.Payload)
			if err != nil {
				t.Error(err)
				return
			}
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Error(err)
				return
			}
			request, err := base64.RawURLEncoding.DecodeString(payload.CSR)
			if err != nil {
				t.Error(err)
				return
			}
			csr, err := x509.ParseCertificateRequest(request)
			if err != nil || csr.CheckSignature() != nil || !slices.Equal(csr.DNSNames, []string{name}) {
				t.Error("无效的证书请求")
				return
			}
			der, err = signCertificate(csr.PublicKey, name)
			if err != nil {
				t.Error(err)
				return
			}
			write(map[string]string{"status": "valid", "certificate": base + "/cert"})
		case "/cert":
			if err := pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("意外的签发机构请求 %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	key, err := NewAccountKey()
	if err != nil {
		t.Fatal(err)
	}
	dns := &challengeDNS{rows: []libdns.Record{libdns.TXT{Name: "keep", Text: "keep"}}}
	lookup := func(_ context.Context, fqdn string) ([]string, error) {
		if fqdn != "_acme-challenge.demo.example.test." || len(dns.rows) != 2 {
			t.Error("错误的域名验证请求")
			return nil, errors.New("错误的域名验证请求")
		}
		return []string{strings.Trim(dns.rows[1].RR().Data, "\"")}, nil
	}
	stale := func(context.Context, string) ([]string, error) {
		return nil, &net.DNSError{IsNotFound: true}
	}
	issuer := Issuer{lookups: []txtLookup{stale, lookup}}
	var prior string
	for range 2 {
		client := &acme.Client{DirectoryURL: server.URL + "/directory", HTTPClient: server.Client()}
		cert, err := issuer.issue(ctx, client, "test@example.org", name, "example.test.", dns, key)
		if err != nil {
			t.Fatalf("申请失败 %v %s", err, diagnose(err))
		}
		if !validCertificate(cert, name) || cert.AccountKey != key || cert.KeyPEM == prior || !cert.ExpiresAt.After(time.Now()) {
			t.Fatal("续期须复用账户密钥并更换站点密钥")
		}
		prior = cert.KeyPEM
	}
	if dns.writes != 2 || dns.deletes != 2 || len(dns.rows) != 1 || dns.rows[0].RR().Name != "keep" {
		t.Fatal("签发完成后应只清理本次验证值")
	}
}

func TestACMEProtectsExistingRecordsAndCleansOnCancellation(t *testing.T) {
	key, _, err := generateKey()
	if err != nil {
		t.Fatal(err)
	}
	client := &acme.Client{Key: key}
	ch := &acme.Challenge{Token: "test"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dns := &challengeDNS{rows: []libdns.Record{libdns.TXT{Name: "_acme-challenge.demo", Text: "other"}}}
	lookup := func(context.Context, string) ([]string, error) { cancel(); return nil, context.Canceled }
	issuer := Issuer{lookups: []txtLookup{lookup}}
	run := func() error { return issuer.validateDNS(ctx, client, dns, demoSite().Name, "example.test.", "", ch) }
	if !errors.Is(run(), ErrConflict) || dns.writes != 0 || dns.deletes != 0 {
		t.Fatal("已有记录不能接管")
	}
	dns.rows = nil
	dns.afterWrite = context.DeadlineExceeded
	if !errors.Is(run(), context.DeadlineExceeded) || len(dns.rows) != 0 || dns.deletes != 1 {
		t.Fatal("厂商写入已成功但响应超时，应精确回收本次验证值")
	}
	dns.afterWrite = nil
	if !errors.Is(run(), ErrChallenge) || len(dns.rows) != 0 || dns.deletes != 2 {
		t.Fatal("取消后应独立清理临时记录")
	}
}

func TestACMEWaitsForPublicationBeforeQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key, _, err := generateKey()
		if err != nil {
			t.Fatal(err)
		}
		dns := &challengeDNS{}
		client := &acme.Client{Key: key}
		issuer := NewIssuer()
		start := time.Now()
		var first time.Time
		issuer.lookups = []txtLookup{func(_ context.Context, fqdn string) ([]string, error) {
			if first.IsZero() {
				first = time.Now()
			}
			return nil, &net.DNSError{Name: fqdn, IsNotFound: true}
		}}
		run := func(ctx context.Context) error {
			err := issuer.validateDNS(ctx, client, dns, demoSite().Name, "example.test.", "", &acme.Challenge{Token: "test"})
			// 超时可能先于最后一次异步查询返回，等查询结束后再读取或重置首次查询时间。
			synctest.Wait()
			return err
		}
		if err := run(t.Context()); !errors.Is(err, ErrChallenge) || first.Sub(start) != 12*time.Second || time.Since(start) != 2*time.Minute {
			t.Fatalf("首次查询或传播上限错误 %v %v %v", err, first.Sub(start), time.Since(start))
		}
		first = time.Time{}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := run(ctx); !errors.Is(err, context.DeadlineExceeded) || !first.IsZero() || len(dns.rows) != 0 || dns.deletes != 2 {
			t.Fatalf("等待期间取消应立即清理本次记录，不能发出查询 %v", err)
		}
	})
}

func TestACMEOnlyUsesConfiguredResolvers(t *testing.T) {
	const fqdn = "_acme-challenge.demo.example.test."
	system := net.DefaultResolver
	if len(NewIssuer().lookups) != 0 {
		t.Fatal("未配置时不能设置额外的 DNS 服务器")
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 1500)
		n, peer, err := server.ReadFromUDP(buf)
		if err != nil {
			done <- err
			return
		}
		var msg dnsmessage.Message
		if err := msg.Unpack(buf[:n]); err != nil || len(msg.Questions) != 1 || msg.Questions[0].Name.String() != fqdn || msg.Questions[0].Type != dnsmessage.TypeTXT {
			done <- errors.New("应只查询当前挑战的 TXT 记录")
			return
		}
		msg.Response = true
		msg.Additionals = nil
		msg.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: msg.Questions[0].Name, Class: dnsmessage.ClassINET},
			Body:   &dnsmessage.TXTResource{TXT: []string{"current-proof"}},
		}}
		reply, err := msg.Pack()
		if err == nil {
			_, err = server.WriteToUDP(reply, peer)
		}
		done <- err
	}()
	issuer := NewIssuer(server.LocalAddr().(*net.UDPAddr).AddrPort())
	if err := issuer.checkTXT(t.Context(), fqdn, "current-proof"); err != nil {
		t.Fatalf("未从指定的 DNS 服务器读取到本次 TXT: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if net.DefaultResolver != system {
		t.Fatal("不应替换系统解析器")
	}
}

func TestACMEPropagationRejectsStaleTXTAndCancelsQueries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stale := func(context.Context, string) ([]string, error) { return []string{"old-proof"}, nil }
		slow := func(ctx context.Context, _ string) ([]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		issuer := Issuer{lookups: []txtLookup{stale, slow}}
		start := time.Now()
		if err := issuer.checkTXT(t.Context(), "example.test.", "proof"); err == nil || time.Since(start) != 3*time.Second {
			t.Fatal("过期的验证值不能通过，单轮慢请求应按时退出")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		issuer.lookups[0] = func(context.Context, string) ([]string, error) {
			cancel()
			return []string{"proof"}, nil
		}
		if err := issuer.checkTXT(ctx, "example.test.", "proof"); !errors.Is(err, context.Canceled) || time.Since(start) != 3*time.Second {
			t.Fatal("取消后应立即退出，不能继续交给签发机构")
		}
	})
}
