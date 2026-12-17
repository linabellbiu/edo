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
	"net/http"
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
	ErrAddress = errors.New("请至少填写一个有效的 HTTP 或 HTTPS 控制面地址，内网和公网地址不能相同")
	errToken   = errors.New("构建机令牌无效，请重新复制完整令牌")
)

type Endpoints struct {
	Private string `json:"private"`
	Public  string `json:"public"`
}

type AccessToken struct {
	Network string `json:"network"`
	URL     string `json:"url"`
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

// 新接入每个地址各签发一个独立随机令牌，身份与并发配额共用。完整令牌（含地址）参与摘要校验。
func issueTokens(id string, endpoints *Endpoints) ([]AccessToken, error) {
	if endpoints == nil {
		// 旧客户端仍使用文件令牌和单独配置的地址。
		return []AccessToken{{Token: id + "." + rand.Text() + rand.Text()}}, nil
	}
	e := *endpoints
	e.Private = strings.TrimRight(strings.TrimSpace(e.Private), "/")
	e.Public = strings.TrimRight(strings.TrimSpace(e.Public), "/")
	if strings.EqualFold(e.Private, e.Public) {
		return nil, ErrAddress
	}
	var tokens []AccessToken
	for _, option := range []AccessToken{{Network: "private", URL: e.Private}, {Network: "public", URL: e.Public}} {
		if option.URL == "" {
			continue
		}
		if !validAddress(option.URL, false) {
			return nil, ErrAddress
		}
		option.Token = id + ".v1." + base64.RawURLEncoding.EncodeToString([]byte(option.URL)) + "." + rand.Text() + rand.Text()
		tokens = append(tokens, option)
	}
	return tokens, nil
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

func parseToken(token string, logger *slog.Logger) (*agent, error) {
	if len(token) > maxTokenBytes {
		return nil, errToken
	}
	parts := strings.Split(token, ".")
	id, err := uuid.Parse(parts[0])
	if err != nil || id.String() != parts[0] {
		return nil, errToken
	}
	var base string
	switch {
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
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		tasks:  make(map[string]context.CancelFunc)}, nil
}

func loadAgent(file string, logger *slog.Logger) (*agent, error) {
	f, err := os.Open(file)
	if err != nil {
		logger.Error("打开构建机令牌失败", "operation", "agent_open_token", "err", err)
		return nil, errors.New("未读取到构建机令牌，请先登记构建机")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxTokenBytes+3))
	if err != nil || len(raw) > maxTokenBytes+2 {
		logger.Error("读取构建机令牌失败", "operation", "agent_read_token", "err", err)
		return nil, errToken
	}
	return parseToken(strings.TrimSpace(string(raw)), logger)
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
	fmt.Fprint(output, "请粘贴内网或公网令牌并按回车（输入不显示） ")
	var raw []byte
	var err error
	if fd := int(input.Fd()); term.IsTerminal(fd) {
		raw, err = term.ReadPassword(fd)
	} else {
		raw, err = bufio.NewReaderSize(input, maxTokenBytes+3).ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(raw) > 0 {
			err = nil
		}
	}
	fmt.Fprintln(output)
	if err != nil {
		logger.WarnContext(ctx, "读取输入失败", "operation", "agent_input", "err", err)
		return errors.New("未读到完整令牌，请在终端重新登记")
	}
	a, err := parseToken(strings.TrimSpace(string(raw)), logger)
	if err != nil {
		return err
	}
	fmt.Fprintln(output, "控制面地址", strings.TrimSuffix(a.base, "/api/v1/build-agent/"))
	if strings.HasPrefix(a.base, "http://") {
		fmt.Fprintln(output, "当前使用 HTTP，令牌和构建数据将明文传输。请仅在可信内网使用。")
	}
	var result verification
	id, _, _ := strings.Cut(a.token, ".")
	if err := a.exchange(ctx, "verify", "", nil, &result, 10*time.Second); err != nil || result.ID != id {
		logger.ErrorContext(ctx, "校验构建机身份失败", "operation", "agent_verify", "agent_id", id, "err", err)
		return errors.New("构建机登记失败，请检查令牌是否有效、所选地址是否可达且控制面版本匹配")
	}
	if err := saveToken(file, a.token); err != nil {
		logger.ErrorContext(ctx, "保存构建机令牌失败", "operation", "agent_save_token", "err", err)
		return errors.New("无法保存构建机令牌，请检查存储权限")
	}
	fmt.Fprintln(output, "构建机令牌已验证并保存。")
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
