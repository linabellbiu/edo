package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"edo/internal/credential"
	"edo/internal/model"
	"edo/internal/repository"
)

type commitAuthorClient struct {
	pipelineRefLister
	calls         int
	metadataCalls int
	message       string
}

func (c *commitAuthorClient) CachedCommitAuthorAt(context.Context, string, string) (string, error) {
	c.calls++
	return "固定代码作者", nil
}

func (c *commitAuthorClient) CachedCommitMetadataAt(context.Context, string, string) (repository.CommitMetadata, error) {
	c.metadataCalls++
	return repository.CommitMetadata{Author: "固定代码作者", Message: c.message}, nil
}

func TestRunCommitAuthorUsesFrozenRepositoryAndDeduplicatesCommit(t *testing.T) {
	s, _, secrets, repoID := newPipelineTestService(t)
	client := &commitAuthorClient{}
	s.repositories = repository.NewService(s.db, secrets, credential.NewService(s.db, secrets), client)
	commit := strings.Repeat("a", 40)
	runs := []model.PipelineRun{
		{ID: "one", CommitSHA: commit, CreatedBy: "发布人", Repositories: []model.PipelineRunRepository{{RepositoryID: repoID}}},
		{ID: "two", CommitSHA: commit, Repositories: []model.PipelineRunRepository{{RepositoryID: repoID}}},
		{ID: "unknown-source", CommitSHA: commit, Application: model.Application{RepositoryID: repoID}, CreatedBy: "发布人"},
	}
	s.attachRunCommitMetadata(context.Background(), runs, 0)
	if runs[0].CommitAuthor != "固定代码作者" || runs[1].CommitAuthor != "固定代码作者" || runs[2].CommitAuthor != "" || client.calls != 1 {
		t.Fatalf("作者不得按发布人或当前应用仓库猜测，同 Commit 应只读取一次: runs=%+v calls=%d", runs, client.calls)
	}
}

func TestLatestWorkflowRunsIncludesFullMessageOnlyForRecentView(t *testing.T) {
	s, db, secrets, repoID := newPipelineTestService(t)
	client := &commitAuthorClient{message: "固定标题\n\n提交正文\n第二行"}
	s.repositories = repository.NewService(db, secrets, credential.NewService(db, secrets), client)
	run := queryRunFixture("latest-message", time.Now().UTC(), model.PipelineRunSucceeded)
	run.CommitMessage = "固定标题"
	run.CommitSHA = strings.Repeat("a", 40)
	run.WorkflowID = "workflow"
	run.CreatedBy = "发布人"
	app := model.Application{ID: run.ApplicationID, Name: "latest_app", RepositoryID: repoID}
	source := model.PipelineRunRepository{ID: "source", PipelineRunID: run.ID, RepositoryID: repoID, CommitSHA: run.CommitSHA}
	for _, item := range []any{&app, &run, &source} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.LatestWorkflowRuns(t.Context())
	if err != nil || len(rows) != 1 || rows[0].CommitAuthor != "固定代码作者" || rows[0].CommitMessage != run.CommitMessage ||
		rows[0].CommitMessageFull != client.message || client.metadataCalls != 1 || client.calls != 0 {
		t.Fatalf("最近运行应一次读取固定提交的作者和说明，保留原摘要: err=%v calls=%+v", err, client)
	}
	history, err := s.QueryRuns(t.Context(), RunQueryOptions{})
	if err != nil || len(history.Runs) != 1 || history.Runs[0].CommitAuthor != "固定代码作者" || history.Runs[0].CommitMessage != run.CommitMessage ||
		client.metadataCalls != 1 || client.calls != 1 {
		t.Fatalf("历史列表只应读取作者，保留原摘要: err=%v calls=%+v", err, client)
	}
	data, err := json.Marshal(history)
	if err != nil || strings.Contains(string(data), "commit_message_full") {
		t.Fatalf("历史列表不应携带完整说明字段: err=%v", err)
	}
	client.message = run.CommitMessage
	rows, err = s.LatestWorkflowRuns(t.Context())
	if err != nil || len(rows) != 1 || rows[0].CommitMessageFull != "" || client.metadataCalls != 2 {
		t.Fatalf("与摘要相同的提交说明不应重复返回: err=%v", err)
	}
}

func TestRunCommitMetadataScopesAndBoundsRepeatedMessages(t *testing.T) {
	s, db, secrets, repoID := newPipelineTestService(t)
	client := &commitAuthorClient{message: "标题\n正文"}
	s.repositories = repository.NewService(db, secrets, credential.NewService(db, secrets), client)
	source := model.PipelineRun{
		ProjectID: "project-a", ApplicationID: "app-a", CommitSHA: strings.Repeat("b", 40),
		CommitMessage: "标题", Repositories: []model.PipelineRunRepository{{RepositoryID: repoID}},
	}
	rows := []model.PipelineRun{source, source, source, source}
	rows[2].ApplicationID = "app-b"
	rows[3].ProjectID = "project-b"
	s.attachRunCommitMetadata(t.Context(), rows, 3*len(client.message))
	if client.metadataCalls != 2 || client.calls != 1 {
		t.Fatalf("相同提交仅可在同一应用及项目内复用，预算用尽后只读取作者: %+v", client)
	}
	for i, row := range rows {
		if (i < 3 && row.CommitMessageFull != client.message) || (i == 3 && row.CommitMessageFull != "") ||
			row.CommitMessage != source.CommitMessage || row.CommitAuthor != "固定代码作者" {
			t.Fatalf("第 %d 条运行的作者、摘要或正文预算错误", i)
		}
	}
}
