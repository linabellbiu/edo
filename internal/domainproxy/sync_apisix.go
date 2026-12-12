package domainproxy

import (
	"context"
	"net/http"
	"strings"
)

func syncAPISIX(ctx context.Context, client *http.Client, t SyncTarget, cert *Certificate, names []string) error {
	if len(names) == 0 {
		return ErrSyncCertificate
	}
	api := adminAPI{client: client, base: strings.TrimSuffix(t.AdminURL, "/") + "/apisix/admin/", key: t.AdminKey, site: Site{ID: t.ID}, certNames: names}
	if err := api.verifyList(ctx, "ssls", false); err != nil {
		return err
	}
	return api.update(ctx, "ssls", map[string]any{"snis": names, "cert": cert.CertPEM, "key": cert.KeyPEM})
}
