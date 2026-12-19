package repository

import (
	"encoding/base64"
	"errors"

	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"edo/internal/logredact"
)

type gitRemoteError struct {
	cause      error
	diagnostic string
	message    string
}

func (e *gitRemoteError) Error() string { return e.diagnostic }
func (e *gitRemoteError) Unwrap() error { return e.cause }

// RemoteErrorMessage 仅返回已分类的远端错误提示，不将 Git 诊断、地址或响应正文发给用户。
func RemoteErrorMessage(err error) string {
	var remote *gitRemoteError
	if errors.As(err, &remote) {
		return remote.message
	}
	return ""
}

func remoteFailure(err error, auth transport.AuthMethod) error {
	message := "无法连接代码仓库，请检查地址、凭据及网络"
	// go-git 会把未经信任的远端响应正文附在这些错误后。只保留原始错误类型用于诊断。
	switch {
	case errors.Is(err, transport.ErrAuthenticationRequired):
		err = transport.ErrAuthenticationRequired
		message = "代码仓库认证失败，请检查 Git 凭据及仓库读取权限"
		if auth == nil {
			message = "代码仓库不允许匿名访问，请在仓库设置中配置 Git 凭据"
		}
	case errors.Is(err, transport.ErrAuthorizationFailed):
		err = transport.ErrAuthorizationFailed
		message = "代码仓库拒绝访问，请检查 Git 凭据及仓库读取权限"
	case errors.Is(err, transport.ErrRepositoryNotFound):
		err = transport.ErrRepositoryNotFound
		message = "远端仓库不存在或不可见，请检查仓库地址及读取权限"
	}
	var token, basic string
	if a, ok := auth.(*githttp.BasicAuth); ok {
		token = a.Password
		basic = base64.StdEncoding.EncodeToString([]byte(a.Username + ":" + token))
	}
	return &gitRemoteError{cause: err, diagnostic: logredact.Text(err.Error(), basic, token), message: message}
}
