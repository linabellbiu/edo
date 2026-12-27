package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"edo/internal/logredact"
	"edo/internal/model"
)

// 元数据读取只缓存少量解码对象，大对象直接从磁盘流式读取。
const metadataObjectCacheBytes = 4 * cache.MiByte

type cachedCommitMessageClient interface {
	CommitMessageCachedAt(context.Context, model.GitRepository, string, string, string, string, bool) (string, error)
}

type cachedCommitAuthorClient interface {
	CachedCommitAuthorAt(context.Context, string, string) (string, error)
}

type CommitMetadata struct {
	Author  string
	Message string
}

type cachedCommitMetadataClient interface {
	CachedCommitMetadataAt(context.Context, string, string) (CommitMetadata, error)
}

func (c *GitClient) CachedCommitAuthorAt(ctx context.Context, directory, commitSHA string) (string, error) {
	commit, err := cachedCommitObjectAt(ctx, directory, commitSHA)
	if err != nil || commit == nil {
		return "", err
	}
	return commitSubject(commit.Author.Name), nil
}

// CachedCommitMetadataAt 从同一个固定提交读取作者与完整说明，超限时由运行记录提供原摘要。
func (c *GitClient) CachedCommitMetadataAt(ctx context.Context, directory, commitSHA string) (CommitMetadata, error) {
	commit, err := cachedCommitObjectAt(ctx, directory, commitSHA)
	if err != nil || commit == nil {
		return CommitMetadata{}, err
	}
	return CommitMetadata{Author: commitSubject(commit.Author.Name), Message: fullCommitMessage(commit.Message)}, nil
}

const maxFullCommitMessageBytes = 64 << 10

func fullCommitMessage(message string) string {
	if len(message) > maxFullCommitMessageBytes || !utf8.ValidString(message) {
		return ""
	}
	message = logredact.Text(strings.TrimSpace(message))
	if len(message) > maxFullCommitMessageBytes {
		return ""
	}
	return message
}

// 只读取固定对象，不访问远端，也不创建缓存。
func cachedCommitObjectAt(ctx context.Context, directory, commitSHA string) (*object.Commit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if directory == "" || !plumbing.IsHash(commitSHA) || plumbing.NewHash(commitSHA).IsZero() {
		return nil, nil
	}
	opened, err := git.PlainOpen(directory)
	if errors.Is(err, git.ErrRepositoryNotExists) || errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	storage, ok := opened.Storer.(*filesystem.Storage)
	if !ok {
		return nil, errors.New("Git 元数据缓存存储类型不可用")
	}
	bounded := filesystem.NewStorageWithOptions(storage.Filesystem(), cache.NewObjectLRU(metadataObjectCacheBytes), filesystem.Options{LargeObjectThreshold: 1 << 20})
	defer bounded.Close()
	objects, err := git.Open(bounded, nil)
	if err != nil {
		return nil, err
	}
	commit, err := pinnedCommitObject(objects, plumbing.NewHash(commitSHA))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, nil
	}
	return commit, err
}

// CommitMessageCachedAt 与检出复用同一落盘对象库；调用方负责持有对应仓库缓存锁。
func (c *GitClient) CommitMessageCachedAt(ctx context.Context, repository model.GitRepository, credential, ref, commitSHA, directory string, historical bool) (string, error) {
	depth := 1
	if historical {
		depth = 100
	}
	return c.commitMessageCachedAt(ctx, repository, credential, ref, commitSHA, directory, depth)
}

func (c *GitClient) commitMessageCachedAt(ctx context.Context, repository model.GitRepository, credential, ref, commitSHA, directory string, depth int) (string, error) {
	commit, err := c.fixedCommitCachedAt(ctx, repository, credential, ref, commitSHA, directory, depth)
	if err != nil {
		return "", err
	}
	return commitSubject(commit.Message), nil
}

func (c *GitClient) fixedCommitCachedAt(ctx context.Context, repository model.GitRepository, credential, ref, commitSHA, directory string, depth int) (*object.Commit, error) {
	queryContext, cancel := context.WithTimeout(ctx, c.config.Timeout)
	defer cancel()
	if err := queryContext.Err(); err != nil {
		return nil, err
	}
	auth, err := c.authMethod(repository, credential)
	if err != nil {
		return nil, err
	}
	reference := plumbing.ReferenceName(strings.TrimSpace(ref))
	if !reference.IsBranch() && !reference.IsTag() && !isPullRequestRef(reference.String()) {
		return nil, errors.New("Git 引用格式无效")
	}
	commitSHA = strings.TrimSpace(commitSHA)
	if !plumbing.IsHash(commitSHA) || plumbing.NewHash(commitSHA).IsZero() {
		return nil, errors.New("Git Commit 格式无效")
	}
	if directory == "" {
		directory, err = os.MkdirTemp("", "edo-git-metadata-*")
		if err != nil {
			return nil, fmt.Errorf("创建 Git 元数据临时目录失败: %w", err)
		}
		defer os.RemoveAll(directory)
	}
	opened, _, err := openCheckoutCache(directory, repository.CloneURL)
	if err != nil {
		return nil, err
	}
	// PlainOpen 的默认对象 LRU 为 96 MiB；标题查询使用较小缓存并允许大对象流式读取。
	storage := opened.Storer.(*filesystem.Storage)
	bounded := filesystem.NewStorageWithOptions(storage.Filesystem(), cache.NewObjectLRU(metadataObjectCacheBytes), filesystem.Options{
		LargeObjectThreshold: 1 << 20,
	})
	defer bounded.Close()
	objects, err := git.Open(bounded, nil)
	if err != nil {
		return nil, fmt.Errorf("打开 Git 元数据缓存失败: %w", err)
	}
	remote, err := objects.Remote("origin")
	if err != nil {
		return nil, fmt.Errorf("读取 Git 元数据远端失败: %w", err)
	}
	hash := plumbing.NewHash(commitSHA)
	if commit, err := pinnedCommitObject(objects, hash); err == nil {
		return commit, nil
	} else if !errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, fmt.Errorf("读取 Git 元数据缓存失败: %w", err)
	}
	// 先固定 SHA；Ref 推进后也不能把旧运行的标题替换成最新提交的标题。
	exact := gitconfig.RefSpec("+" + hash.String() + ":refs/edo/metadata/exact")
	fetchErr := remote.FetchContext(queryContext, &git.FetchOptions{Auth: auth, RefSpecs: []gitconfig.RefSpec{exact}, Depth: 1, Tags: git.NoTags})
	if fetchErr == nil || errors.Is(fetchErr, git.NoErrAlreadyUpToDate) {
		commit, err := pinnedCommitObject(objects, hash)
		if err != nil {
			return nil, fmt.Errorf("读取 Git 固定 Commit 失败: %w", err)
		}
		return commit, nil
	}
	if !errors.Is(fetchErr, git.ErrExactSHA1NotSupported) {
		return nil, fmt.Errorf("读取 Git 提交信息失败: %w", remoteFailure(fetchErr, auth))
	}
	if err := queryContext.Err(); err != nil {
		return nil, err
	}
	// 仅在服务端明确不支持按 SHA 获取时回退；认证、证书、网络和协议错误不得重复请求。
	refspec := gitconfig.RefSpec("+" + reference.String() + ":refs/edo/metadata/ref")
	if err := remote.FetchContext(queryContext, &git.FetchOptions{Auth: auth, RefSpecs: []gitconfig.RefSpec{refspec}, Depth: depth, Tags: git.NoTags}); err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return nil, fmt.Errorf("读取 Git 提交信息失败: %w", remoteFailure(err, auth))
	}
	commit, err := pinnedCommitObject(objects, hash)
	if err != nil {
		return nil, fmt.Errorf("读取 Git 固定 Commit 失败: %w", err)
	}
	return commit, nil
}

func commitSubject(message string) string {
	subject, _, _ := strings.Cut(message, "\n")
	subject = strings.TrimSpace(subject)
	characters := 0
	for offset := range subject {
		if characters == 255 {
			subject = subject[:offset]
			break
		}
		characters++
	}
	// 防止短标题仍持有整个大提交说明的底层字符串。
	return strings.Clone(subject)
}
