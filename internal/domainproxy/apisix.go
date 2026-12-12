package domainproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// APISIX 3.x 的单项和列表共用 value 封装。避免把响应中的密钥存入日志。
type apiItem struct {
	Key   string `json:"key"`
	Value struct {
		ID     string            `json:"id"`
		Labels map[string]string `json:"labels"`
		Host   string            `json:"host"`
		Hosts  []string          `json:"hosts"`
		SNIs   []string          `json:"snis"`
	} `json:"value"`
}

type apiList []apiItem

func (items *apiList) UnmarshalJSON(data []byte) error {
	// APISIX 3.19 的 Lua 空表可能序列化为 {}。后续仍须核对 total 恰为 0。
	if bytes.Equal(data, []byte("{}")) {
		*items = apiList{}
		return nil
	}
	return json.Unmarshal(data, (*[]apiItem)(items))
}

type adminAPI struct {
	client    *http.Client
	base, key string
	site      Site
	// 独立证书按目标持有，可含多个 SNI，不能接管应用路由名下的 SSL。
	certNames []string
}

func (a adminAPI) request(ctx context.Context, method, resource string, input, output any) (bool, error) {
	var data []byte
	var err error
	if input != nil {
		data, err = json.Marshal(input)
		if err != nil {
			return false, err
		}
	}
	r, err := http.NewRequestWithContext(ctx, method, a.base+resource, bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	r.Header.Set("X-API-KEY", a.key)
	r.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(r)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return false, fmt.Errorf("APISIX %s %s 状态码 %d", method, resource, resp.StatusCode)
	}
	if output != nil {
		if err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(output); err != nil {
			return false, fmt.Errorf("读取 APISIX %s: %w", resource, err)
		}
	}
	return true, nil
}

func (a adminAPI) owned(item apiItem, kind string) bool {
	v := item.Value
	if v.ID != a.site.ID || !strings.HasSuffix(item.Key, "/"+kind+"/"+a.site.ID) {
		return false
	}
	if len(a.certNames) != 0 {
		if kind != "ssls" || v.Labels["edo_certificate"] != a.site.ID || v.Labels["edo_site"] != "" {
			return false
		}
		names := slices.Clone(v.SNIs)
		slices.Sort(names)
		return slices.Equal(names, a.certNames)
	}
	if v.Labels["edo_site"] != a.site.ID || v.Labels["edo_certificate"] != "" {
		return false
	}
	if kind == "ssls" {
		return slices.Equal(v.SNIs, []string{a.site.Name})
	}
	return v.Host == a.site.Name && len(v.Hosts) == 0
}

func (a adminAPI) verifyList(ctx context.Context, kind string, expectMissing bool) error {
	const size = 100
	seen := make(map[string]bool)
	for page := 1; page <= 100; page++ {
		var result struct {
			Total *int    `json:"total"`
			List  apiList `json:"list"`
		}
		found, err := a.request(ctx, http.MethodGet, fmt.Sprintf("%s?page=%d&page_size=%d", kind, page, size), nil, &result)
		if err != nil {
			return err
		}
		if !found || result.Total == nil || *result.Total < 0 || result.List == nil || len(result.List) == 0 && *result.Total != 0 {
			return errors.New("网关未返回完整的资源列表")
		}
		for _, item := range result.List {
			v := item.Value
			if v.ID == "" || seen[v.ID] {
				return errors.New("网关资源标识缺失或重复")
			}
			seen[v.ID] = true
			if v.ID == a.site.ID {
				if expectMissing || !a.owned(item, kind) {
					return ErrConflict
				}
				continue
			}
			if expectMissing {
				continue
			}
			names := append(slices.Clone(v.Hosts), v.Host)
			if kind == "ssls" {
				names = v.SNIs
			}
			for _, n := range names {
				n = strings.ToLower(strings.TrimSuffix(n, "."))
				if n == a.site.Name || slices.Contains(a.certNames, n) {
					return ErrConflict
				}
			}
		}
		if len(seen) == *result.Total {
			return nil
		}
		if len(seen) > *result.Total || len(result.List) < size {
			return errors.New("网关资源列表已变化")
		}
	}
	return errors.New("网关资源超过分页上限")
}

func (a adminAPI) update(ctx context.Context, kind string, body map[string]any) error {
	if len(a.certNames) > 0 && (kind != "ssls" || body == nil) {
		return ErrConflict
	}
	path := kind + "/" + a.site.ID
	var existing apiItem
	found, err := a.request(ctx, http.MethodGet, path, nil, &existing)
	if err != nil {
		return err
	}
	if found && !a.owned(existing, kind) {
		return ErrConflict
	}
	if body == nil {
		if !found {
			// 管理端反向代理异常也会返回 404。只有 APISIX 列表确认缺失才算释放成功。
			return a.verifyList(ctx, kind, true)
		}
		deleted, err := a.request(ctx, http.MethodDelete, path, nil, nil)
		if err == nil && !deleted {
			return a.verifyList(ctx, kind, true)
		}
		return err
	}
	if len(a.certNames) != 0 {
		body["labels"] = map[string]string{"edo_certificate": a.site.ID}
	} else {
		body["labels"] = map[string]string{"edo_site": a.site.ID}
	}
	var saved apiItem
	ok, err := a.request(ctx, http.MethodPut, path, body, &saved)
	if err != nil {
		return err
	}
	if !ok || !a.owned(saved, kind) {
		return errors.New("网关未确认应用域名归属")
	}
	return nil
}

func apisix(ctx context.Context, client *http.Client, c Config, s Site, cert *Certificate, remove bool) error {
	a := adminAPI{client: client, base: strings.TrimSuffix(c.AdminURL, "/") + "/apisix/admin/", key: c.AdminKey, site: s}
	if remove {
		if err := a.update(ctx, "routes", nil); err != nil {
			return err
		}
		if c.TLS {
			return a.update(ctx, "ssls", nil)
		}
		return nil
	}
	if err := a.verifyList(ctx, "routes", false); err != nil {
		return err
	}
	if c.TLS {
		if err := a.verifyList(ctx, "ssls", false); err != nil {
			return err
		}
		if err := a.update(ctx, "ssls", map[string]any{"snis": []string{s.Name}, "cert": cert.CertPEM, "key": cert.KeyPEM}); err != nil {
			return err
		}
	}
	u, _ := url.Parse(s.Upstream)
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	return a.update(ctx, "routes", map[string]any{
		"host": s.Name, "uri": "/*", "enable_websocket": true,
		"upstream": map[string]any{"type": "roundrobin", "scheme": u.Scheme, "nodes": []map[string]any{{"host": u.Hostname(), "port": port, "weight": 1}}},
	})
}
