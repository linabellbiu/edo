package domainproxy

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/ssh"

	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/sshclient"
)

//go:embed sync_host.sh
var syncHostScript string

func syncHost(ctx context.Context, target SyncTarget, cert *Certificate, host *model.Host, secrets *secret.Manager) error {
	err := managedSSH(ctx, target.HostID, host, secrets, func(bundle sshclient.Bundle) (string, io.Reader, error) {
		return syncHostCommand(target, cert, bundle)
	})
	if exit, ok := errors.AsType[*ssh.ExitError](err); ok && (exit.ExitStatus() == 46 || exit.ExitStatus() == 47) {
		return ErrSyncReload
	}
	return err
}

func syncHostCommand(t SyncTarget, cert *Certificate, bundle sshclient.Bundle) (string, io.Reader, error) {
	archive, err := managedArchive(map[string]string{"cert.pem": cert.CertPEM, "key.pem": cert.KeyPEM})
	if err != nil {
		return "", nil, err
	}
	script := strings.ReplaceAll(syncHostScript, "'", "'\\''")
	command := fmt.Sprintf("sh -c '%s' sh '%s' '%s' '%s' '%s'", script, t.ID, t.CertPath, t.KeyPath, t.Kind)
	return managedCommand(command, bytes.NewReader(archive), bundle)
}
