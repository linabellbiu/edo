package assistant

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// 手册与 API 同一版本。运行时不从磁盘、用户输入或网络加载文档。
//
//go:embed knowledge/*/*.md
var guideFiles embed.FS

type GuideSummary struct {
	ID       string `yaml:"id" json:"id"`
	Title    string `yaml:"title" json:"title"`
	Path     string `yaml:"path" json:"path"`
	Keywords string `yaml:"keywords" json:"keywords"`
}

type GuideStep struct {
	Target string `json:"target"`
	Path   string `json:"path,omitempty"`
	Text   string `json:"text"`
}

type Guide struct {
	GuideSummary
	Steps        []GuideStep `json:"steps"`
	Problems     []string    `json:"problems"`
	Verification string      `json:"verification"`
}

type guideCatalog struct {
	summaries []GuideSummary
	details   map[string]Guide
	entries   []knowledgeEntry
}

var (
	guideID            = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	guidePath          = regexp.MustCompile(`^/(?:[a-z][a-z0-9-]*(?:\?view=[a-z-]+)?)?$`)
	guideStep          = regexp.MustCompile(`^([1-9][0-9]*)\. \[([a-z][a-z0-9-]{0,63})\](?:\(([^)]+)\))? (.+)$`)
	manuals, manualErr = loadGuides(guideFiles)
)

// 只解析 EDO 手册约定的步骤和排障列表，界面以纯文本展示，模型不接收定位标记。
func parseGuide(data string) (Guide, string, error) {
	var guide Guide
	header, body, ok := strings.Cut(strings.ReplaceAll(data, "\r\n", "\n"), "\n---\n")
	if !ok || !strings.HasPrefix(header, "---\n") {
		return Guide{}, "", errors.New("缺少手册元数据")
	}
	decoder := yaml.NewDecoder(strings.NewReader(header))
	decoder.KnownFields(true)
	if err := decoder.Decode(&guide.GuideSummary); err != nil {
		return Guide{}, "", err
	}
	if !guideID.MatchString(guide.ID) || !guidePath.MatchString(guide.Path) || strings.TrimSpace(guide.Title) == "" || len(strings.Fields(guide.Keywords)) == 0 {
		return Guide{}, "", errors.New("手册标识、路径、标题或检索词无效")
	}
	steps, rest, hasFAQ := strings.Cut(strings.TrimSpace(body), "\n## 常见问题\n")
	questions, verification, hasCheck := strings.Cut(rest, "\n## 验证\n")
	guide.Verification = strings.TrimSpace(verification)
	if !strings.HasPrefix(steps, "## 操作步骤\n") || !hasFAQ || !hasCheck || guide.Verification == "" {
		return Guide{}, "", errors.New("手册须包含操作步骤、常见问题和验证")
	}
	var text strings.Builder
	text.WriteString("## 操作步骤\n")
	for line := range strings.Lines(strings.TrimPrefix(steps, "## 操作步骤\n")) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		m := guideStep.FindStringSubmatch(line)
		if m == nil || m[1] != strconv.Itoa(len(guide.Steps)+1) || (m[3] != "" && !guidePath.MatchString(m[3])) {
			return Guide{}, "", fmt.Errorf("第 %d 步格式错误", len(guide.Steps)+1)
		}
		guide.Steps = append(guide.Steps, GuideStep{Target: m[2], Path: m[3], Text: m[4]})
		fmt.Fprintf(&text, "%s. %s\n", m[1], m[4])
	}
	for line := range strings.Lines(questions) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if !strings.HasPrefix(line, "- ") {
			return Guide{}, "", errors.New("常见问题须按条目编写")
		}
		guide.Problems = append(guide.Problems, strings.TrimPrefix(line, "- "))
	}
	if len(guide.Steps) == 0 || len(guide.Problems) == 0 {
		return Guide{}, "", errors.New("操作步骤或常见问题为空")
	}
	text.WriteString("## 常见问题\n" + rest)
	return guide, text.String(), nil
}

func loadGuides(files fs.FS) (guideCatalog, error) {
	names, err := fs.Glob(files, "knowledge/*/*.md")
	if err != nil || len(names) == 0 {
		return guideCatalog{}, fmt.Errorf("无法读取手册目录: %v", err)
	}
	catalog := guideCatalog{details: make(map[string]Guide)}
	for _, name := range names {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return guideCatalog{}, err
		}
		g, content, err := parseGuide(string(data))
		if err != nil {
			return guideCatalog{}, fmt.Errorf("%s: %w", name, err)
		}
		if _, exists := catalog.details[g.ID]; exists || path.Base(name) != g.ID+".md" {
			return guideCatalog{}, fmt.Errorf("%s: 标识重复或与文件名不符", name)
		}
		// 同一关键词的大小写变体只计一次。
		var words []string
		seen := make(map[string]bool)
		for _, word := range strings.Fields(strings.ToLower(g.Keywords)) {
			if !seen[word] {
				words = append(words, word)
				seen[word] = true
			}
		}
		g.Keywords = strings.Join(words, " ")
		catalog.details[g.ID] = g
		catalog.summaries = append(catalog.summaries, g.GuideSummary)
		catalog.entries = append(catalog.entries, knowledgeEntry{Source: "edo_manual", ID: g.ID, Title: g.Title,
			Path: g.Path, keywords: g.Keywords, Content: content})
	}
	return catalog, nil
}

// Manual 返回只读目录或按固定标识取单篇，调用方须先校验 assistant.read。
func Manual(id string) (any, error) {
	if manualErr != nil {
		return nil, manualErr
	}
	if id == "" {
		return manuals.summaries, nil
	}
	g, ok := manuals.details[id]
	if !ok {
		return nil, ErrGuideNotFound
	}
	return g, nil
}

var ErrGuideNotFound = errors.New("找不到这篇操作手册")
