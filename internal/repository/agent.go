package repository

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"edo/internal/config"
	"edo/internal/logredact"
	"edo/internal/model"
)

// AgentSource 只传固定版本和传输元数据。控制面的 Git、托管平台凭据均不下发。
type AgentSource struct {
	ProjectID, RepositoryID, Ref, CommitSHA string
	CloneURL                                string
	Provider                                model.GitProvider
	AuthType                                model.GitAuthType
	AllowInsecureHTTP                       bool
	Timeout                                 time.Duration
}

func gitBinding(url string, auth model.GitAuthType) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(string(auth)+"\x00"+url)))
}

// PrepareAgentCheckout 在构建机领取任务后复核实际仓库与应用授权。
// 私有仓库未绑定本机凭据时沿用控制面检出，绝不把用户的长期凭据交给构建机。
func (s *Service) PrepareAgentCheckout(ctx context.Context, project, id, ref, commit, executionKey string, bindings []string) (*AgentSource, *CheckoutLease, error) {
	repo, err := s.Find(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if !repo.IsActive || repo.ProjectID != project || project == "" || executionKey == "" || len(executionKey) > 256 {
		return nil, nil, ErrRepositoryNotFound
	}
	credential, err := s.resolveCredential(ctx, repo)
	if err != nil {
		return nil, nil, err
	}
	if repo.AuthType != model.GitAuthNone && credential == "" {
		return nil, nil, ErrInvalidCredential
	}
	if _, err = validateCloneURL(repo.CloneURL, repo.AllowInsecureHTTP); err != nil {
		return nil, nil, err
	}
	src := &AgentSource{ProjectID: project, RepositoryID: id, Ref: ref, CommitSHA: commit, Timeout: config.DefaultGitTimeout}
	if client, ok := s.git.(*GitClient); ok && client.config.Timeout > 0 {
		src.Timeout = client.config.Timeout
	}
	if !strings.Contains(repo.CloneURL, "?") && (repo.AuthType == model.GitAuthNone || slices.Contains(bindings, gitBinding(repo.CloneURL, repo.AuthType))) {
		src.CloneURL, src.Provider, src.AuthType, src.AllowInsecureHTTP = repo.CloneURL, repo.Provider, repo.AuthType, repo.AllowInsecureHTTP
		return src, nil, nil
	}
	lease, err := s.checkoutResolved(ctx, repo, credential, ref, commit, executionKey)
	return src, lease, err
}

type agentBinding struct {
	Username   string `json:"username"`
	TokenFile  string `json:"token_file"`
	SSHKeyFile string `json:"ssh_key_file"`
}

// AgentGit 独立于控制面数据库，只接受宿主机挂载的、与完整仓库地址匹配的凭据。
type AgentGit struct {
	checkoutLockSet
	directory string
	bindings  map[string]agentBinding
}

func NewAgentGit(directory string) (*AgentGit, error) {
	g := &AgentGit{directory: directory, bindings: map[string]agentBinding{}}
	if directory == "" {
		return g, nil
	}
	f, err := os.OpenInRoot(directory, "config.json")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	var entries map[string]agentBinding
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &entries) != nil || len(entries) > 1024 {
		return nil, ErrInvalidCredential
	}
	for url, b := range entries {
		clone, err := validateCloneURL(url, false)
		if err != nil || clone != url || strings.Contains(url, "?") || (b.TokenFile == "") == (b.SSHKeyFile == "") {
			return nil, ErrInvalidCredential
		}
		auth, file := model.GitAuthToken, b.TokenFile
		if b.SSHKeyFile != "" {
			auth, file = model.GitAuthSSHKey, b.SSHKeyFile
		}
		if !filepath.IsLocal(file) || file == "." || (auth == model.GitAuthToken) != strings.HasPrefix(url, "https://") {
			return nil, ErrInvalidCredential
		}
		g.bindings[gitBinding(url, auth)] = b
	}
	return g, nil
}

// 只上报可用地址的摘要，不上报文件名、用户名或凭据。
func (g *AgentGit) Bindings() []string {
	keys := make([]string, 0, len(g.bindings))
	for key := range g.bindings {
		keys = append(keys, key)
	}
	return keys
}

func (g *AgentGit) credential(src AgentSource) (string, string, error) {
	if src.AuthType == model.GitAuthNone {
		return "", "", nil
	}
	b, ok := g.bindings[gitBinding(src.CloneURL, src.AuthType)]
	if !ok {
		return "", "", ErrInvalidCredential
	}
	filename := b.TokenFile
	if src.AuthType == model.GitAuthSSHKey {
		filename = b.SSHKeyFile
	}
	file, err := os.OpenInRoot(g.directory, filename)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	value := strings.TrimSpace(string(data))
	if err != nil || len(data) > 64<<10 || value == "" {
		return "", "", ErrInvalidCredential
	}
	return b.Username, value, nil
}

func (src AgentSource) objectCache(root string) string {
	key := sha256.Sum256([]byte(src.ProjectID + "\x00" + src.RepositoryID + "\x00" + gitBinding(src.CloneURL, src.AuthType)))
	return filepath.Join(root, fmt.Sprintf("%x", key))
}

func (g *AgentGit) Checkout(ctx context.Context, src AgentSource, root, destination string) (bool, error) {
	if src.ProjectID == "" || src.RepositoryID == "" || src.Timeout <= 0 || strings.Contains(src.CloneURL, "?") {
		return false, ErrInvalidRepository
	}
	url, err := validateCloneURL(src.CloneURL, src.AllowInsecureHTTP)
	if err != nil || url != src.CloneURL {
		return false, ErrInvalidRepository
	}
	username, secret, err := g.credential(src)
	if err != nil {
		return false, err
	}
	repo := model.GitRepository{Provider: src.Provider, CloneURL: url, AuthType: src.AuthType, Username: username, AllowInsecureHTTP: src.AllowInsecureHTTP}
	client := &GitClient{config: config.Git{Timeout: src.Timeout, KnownHostsFile: filepath.Join(g.directory, "known_hosts")}, ephemeral: true}
	dir := src.objectCache(root)
	release, err := g.acquireCheckoutLock(ctx, dir)
	if err != nil {
		return false, err
	}
	defer release()
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return false, ErrInvalidRepository
	}
	hit, err := client.CheckoutCachedAt(ctx, repo, secret, src.Ref, src.CommitSHA, destination, dir)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		// Git 远端可能在错误中回显 HTTP 认证头，诊断日志也不能携带原始凭据。
		if username == "" && src.AuthType == model.GitAuthToken {
			username = defaultTokenUsername(src.Provider)
		}
		var basic string
		if secret != "" {
			basic = base64.StdEncoding.EncodeToString([]byte(username + ":" + secret))
		}
		diagnostic := logredact.Text(err.Error(), secret, basic)
		if message := RemoteErrorMessage(err); message != "" {
			return false, &gitRemoteError{diagnostic: diagnostic, message: message}
		}
		return false, errors.New(diagnostic)
	}
	return hit, nil
}
