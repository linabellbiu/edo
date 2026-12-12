package domainproxy

import (
	"archive/tar"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"edo/internal/hostcredential"
	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/sshclient"
)

//go:embed nginx.sh
var nginxScript string

func nginx(ctx context.Context, c Config, s Site, cert *Certificate, host *model.Host, secrets *secret.Manager, remove bool) error {
	return managedSSH(ctx, c.HostID, host, secrets, func(bundle sshclient.Bundle) (string, io.Reader, error) {
		return nginxCommand(c, s, cert, bundle, remove)
	})
}

func managedSSH(ctx context.Context, hostID string, host *model.Host, secrets *secret.Manager, commandFor func(sshclient.Bundle) (string, io.Reader, error)) error {
	if host == nil || secrets == nil || host.ID != hostID || host.Mode != model.HostModeSSH || !host.IsActive || !sshclient.ValidFingerprint(host.SSHHostKeyFingerprint) {
		return errors.New("网关主机不可用或缺少已验证的主机指纹")
	}
	raw, err := secrets.Decrypt(host.SSHCredentialCiphertext, hostcredential.AAD(host.ID))
	if err != nil {
		return err
	}
	var bundle sshclient.Bundle
	if err = json.Unmarshal([]byte(raw), &bundle); err != nil {
		return err
	}
	address := url.URL{Scheme: "ssh", User: url.User(host.SSHUsername), Host: net.JoinHostPort(host.Address, strconv.Itoa(host.SSHPort))}
	connector, err := sshclient.NewConnector(address.String(), bundle, host.SSHHostKeyFingerprint, 8*time.Second)
	if err != nil {
		return err
	}
	client, err := connector.ConnectPinned(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	command, input, err := commandFor(bundle)
	if err != nil {
		return err
	}
	session.Stdin = input
	if err = session.Run(command); err != nil {
		if e, ok := errors.AsType[*ssh.ExitError](err); ok && e.ExitStatus() == 42 {
			return ErrConflict
		}
		return err
	}
	return nil
}

// 只在命令中携带校验过的路径与站点标识。密钥由 SSH 标准输入传递，远端不回显配置。
func nginxCommand(c Config, s Site, cert *Certificate, bundle sshclient.Bundle, remove bool) (string, io.Reader, error) {
	var input io.Reader
	action := "remove"
	if !remove {
		action = "apply"
		if c.TLS {
			action = "tls"
		}
		data, err := nginxFiles(c, s, cert)
		if err != nil {
			return "", nil, err
		}
		input = bytes.NewReader(data)
	} else {
		input = strings.NewReader("")
	}
	script := strings.ReplaceAll(nginxScript, "'", "'\\''")
	command := fmt.Sprintf("sh -c '%s' sh '%s' '%s' '%s' '%s'", script, c.ConfigDir, s.ID, s.Name, action)
	return managedCommand(command, input, bundle)
}

func managedCommand(command string, input io.Reader, bundle sshclient.Bundle) (string, io.Reader, error) {
	if bundle.UseSudo {
		password := bundle.SudoPassword
		if password == "" {
			password = bundle.Password
		}
		command = "sudo -n -- " + command
		if password != "" {
			// 认证与二进制输入分帧，sudo 免密时也不会把密码传递给 tar。
			command = `sh -c 'set +ax; IFS= read -r p || exit 70; printf "%s\n" "$p" | sudo -S -p "" -v || exit 71; unset p; "$@"; exit "$?"' sh ` + command
			input = io.MultiReader(strings.NewReader(password+"\n"), input)
		}
	}
	return command, input, nil
}

func nginxFiles(c Config, s Site, cert *Certificate) ([]byte, error) {
	stem := "edo-" + s.ID
	u, _ := url.Parse(s.Upstream)
	var conf strings.Builder
	fmt.Fprintf(&conf, "# EDO %s %s\nserver {\n    listen 80;\n    server_name %s;\n", s.ID, s.Name, s.Name)
	if c.IPv6 {
		conf.WriteString("    listen [::]:80;\n")
	}
	if c.TLS {
		if c.IPv6 {
			conf.WriteString("    listen [::]:443 ssl;\n")
		}
		fmt.Fprintf(&conf, "    listen 443 ssl;\n    ssl_certificate %s/%s.crt;\n    ssl_certificate_key %s/%s.key;\n", c.ConfigDir, stem, c.ConfigDir, stem)
	}
	fmt.Fprintf(&conf, `    location / {
        proxy_pass %s://%s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_ssl_server_name on;
    }
}
`, u.Scheme, u.Host)
	files := map[string]string{stem + ".conf": conf.String()}
	if c.TLS {
		files[stem+".crt"] = cert.CertPEM
		files[stem+".key"] = cert.KeyPEM
	}
	return managedArchive(files)
}

func managedArchive(files map[string]string) ([]byte, error) {
	var b bytes.Buffer
	writer := tar.NewWriter(&b)
	for name, body := range files {
		if err := writer.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0600}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(writer, body); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
