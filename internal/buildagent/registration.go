package buildagent

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/term"

	"edo/internal/netguard"
)

const maxTokenBytes = 2048

var (
	errAddress = errors.New("请填写构建机可访问的 HTTP 或 HTTPS 控制面地址，不含路径、参数或凭据")
	errToken   = errors.New("构建机令牌无效，请重新复制完整令牌")
)

type AccessToken struct {
	Network string `json:"network"`
	Token   string `json:"token"`
}

type verification struct {
	ID string `json:"id"`
}

func validAddress(base string, legacy bool) bool {
	if len(base) > 1024 || strings.ContainsAny(base, "?#\\,， \t\r\n") {
		return false
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.HasSuffix(u.Host, ":") ||
		(u.Scheme != "http" && u.Scheme != "https") || (!legacy && u.Path != "") {
		return false
	}
	if netguard.IsDockerHostAlias(u.Hostname()) {
		return false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	return true
}

// 令牌只携带构建机身份、协议版本、网络范围和随机值。完整令牌参与摘要校验。
func issueToken(id, network string) *AccessToken {
	return &AccessToken{Network: network, Token: id + ".v2." + network + "." + rand.Text() + rand.Text()}
}

func tokenPath() string {
	if file := os.Getenv("EDO_AGENT_TOKEN_FILE"); file != "" {
		return file
	}
	return "/run/secrets/edo-agent"
}

func decodeAddress(encoded string) (string, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || !validAddress(string(raw), false) {
		return "", errToken
	}
	return string(raw), nil
}

func parseToken(token, address string, logger *slog.Logger) (*agent, error) {
	if len(token) > maxTokenBytes {
		return nil, errToken
	}
	parts := strings.Split(token, ".")
	id, err := uuid.Parse(parts[0])
	if err != nil || id.String() != parts[0] {
		return nil, errToken
	}
	var base, scope string
	switch {
	case len(parts) == 4 && parts[1] == "v2":
		scope = parts[2]
		if scope != privateNetwork && scope != publicNetwork {
			return nil, errToken
		}
		base = strings.TrimRight(strings.TrimSpace(address), "/")
		if !validAddress(base, false) {
			return nil, errAddress
		}
		u, _ := url.Parse(base)
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !permitsIP(scope, ip) {
			return nil, errScope
		}
	case address != "":
		// 交互登记不接受没有明确网络类型的旧令牌。
		return nil, errToken
	case len(parts) == 4 && parts[1] == "v1":
		base, err = decodeAddress(parts[2])
		if err != nil {
			return nil, err
		}
	case len(parts) == 2 && len(token) <= 180:
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("EDO_AGENT_URL")), "/")
		if !validAddress(base, true) {
			return nil, errors.New("旧令牌缺少控制面地址，请使用内网或公网令牌，或保留原 EDO_AGENT_URL")
		}
	default:
		return nil, errToken
	}
	secret := parts[len(parts)-1]
	if len(secret) < 52 || strings.Trim(secret, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		return nil, errToken
	}
	return &agent{base: base + "/api/v1/build-agent/", token: token, logger: logger,
		client: controlClient(scope, logger),
		tasks:  make(map[string]context.CancelFunc)}, nil
}

func loadAgent(file string, logger *slog.Logger) (*agent, error) {
	f, err := os.Open(file)
	if err != nil {
		logger.Error("打开构建机令牌失败", "operation", "agent_open_token", "err", err)
		return nil, errors.New("未读取到构建机令牌，请先登记构建机")
	}
	defer f.Close()
	const maxCredentials = maxTokenBytes + 1024 + 3
	raw, err := io.ReadAll(io.LimitReader(f, maxCredentials+1))
	if err != nil || len(raw) > maxCredentials {
		logger.Error("读取构建机令牌失败", "operation", "agent_read_token", "err", err)
		return nil, errToken
	}
	token, address, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	a, err := parseToken(token, address, logger)
	if err != nil {
		logger.Warn("本地构建机登记信息无效", "operation", "agent_load", "err", err)
	}
	return a, err
}

// Register 在临时容器中运行，只有验证成功后才原子替换已存令牌。
func Register(ctx context.Context, logger *slog.Logger, input *os.File, output io.Writer, ifMissing bool) error {
	file := tokenPath()
	if ifMissing {
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			_, err = loadAgent(file, logger)
			return err
		}
	}
	reader := bufio.NewReaderSize(input, maxTokenBytes+3)
	fmt.Fprint(output, "请输入控制面地址（含 http:// 或 https://） ")
	line, readErr := reader.ReadSlice('\n')
	address := strings.TrimRight(strings.TrimSpace(string(line)), "/")
	if readErr != nil || !validAddress(address, false) {
		logger.WarnContext(ctx, "控制面地址无效", "operation", "agent_input_address", "err", errors.Join(errAddress, readErr))
		return errAddress
	}
	if strings.HasPrefix(strings.ToLower(address), "http://") {
		fmt.Fprintln(output, "HTTP 会明文传输令牌和构建数据，请仅在可信内网使用。")
	}
	fmt.Fprint(output, "请粘贴构建机令牌并按回车（输入不显示） ")
	var raw []byte
	var err error
	if fd := int(input.Fd()); term.IsTerminal(fd) {
		raw, err = term.ReadPassword(fd)
	} else {
		raw, err = reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(raw) > 0 {
			err = nil
		}
	}
	fmt.Fprintln(output)
	if err != nil {
		logger.WarnContext(ctx, "读取输入失败", "operation", "agent_input", "err", err)
		return errors.New("未读到完整令牌，请在终端重新登记")
	}
	a, err := parseToken(strings.TrimSpace(string(raw)), address, logger)
	if err != nil {
		logger.WarnContext(ctx, "构建机登记参数无效", "operation", "agent_register", "err", err)
		return err
	}
	defer a.client.CloseIdleConnections()
	fmt.Fprintln(output, "控制面地址", address)
	var result verification
	id, _, _ := strings.Cut(a.token, ".")
	if err := a.exchange(ctx, "verify", "", nil, &result, 10*time.Second); err != nil || result.ID != id {
		logger.ErrorContext(ctx, "校验构建机身份失败", "operation", "agent_verify", "agent_id", id, "err", err)
		if errors.Is(err, errScope) {
			return errScope
		}
		return errors.New("构建机登记失败，请检查令牌是否有效、地址是否可达且控制面版本匹配")
	}
	if err := saveToken(file, a.token+"\n"+address); err != nil {
		logger.ErrorContext(ctx, "保存构建机令牌失败", "operation", "agent_save_token", "err", err)
		return errors.New("无法保存构建机令牌，请检查存储权限")
	}
	fmt.Fprintln(output, "构建机已验证，地址和令牌已保存。")
	return nil
}

func saveToken(file, token string) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".agent-token-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(token)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), file)
}
