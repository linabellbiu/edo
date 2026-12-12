package domainproxy

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libdns/libdns"
	"golang.org/x/crypto/acme"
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
			t.Fatal("错误的域名验证请求")
		}
		return []string{strings.Trim(dns.rows[1].RR().Data, "\"")}, nil
	}
	var prior string
	for range 2 {
		client := &acme.Client{DirectoryURL: server.URL + "/directory", HTTPClient: server.Client()}
		cert, err := issue(ctx, client, lookup, "test@example.org", name, "example.test.", dns, key)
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
	run := func() error { return validateDNS(ctx, client, lookup, dns, demoSite().Name, "example.test.", "", ch) }
	if !errors.Is(run(), ErrConflict) || dns.writes != 0 || dns.deletes != 0 {
		t.Fatal("已有记录不能接管")
	}
	dns.rows = nil
	dns.afterWrite = context.DeadlineExceeded
	if !errors.Is(run(), context.DeadlineExceeded) || len(dns.rows) != 0 || dns.deletes != 1 {
		t.Fatal("厂商写入已成功但响应超时，应精确回收本次验证值")
	}
	dns.afterWrite = nil
	if !errors.Is(run(), errChallenge) || len(dns.rows) != 0 || dns.deletes != 2 {
		t.Fatal("取消后应独立清理临时记录")
	}
}
