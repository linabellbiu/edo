package dockerengine

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	dockerImagePlaceholder         = "${EDO_IMAGE}"
	dockerContainerNamePlaceholder = "${EDO_CONTAINER_NAME}"
	dockerContainerIDPlaceholder   = "${EDO_CONTAINER_ID}"
)

type dockerCommandStep struct {
	operator  syntax.BinCmdOperator
	arguments []string
	managed   bool
}

type dockerRunTemplate struct {
	update     bool
	steps      []dockerCommandStep
	runIndex   int
	imageIndex int
	hasName    bool
	hasDetach  bool
	hasInit    bool
	hasNetwork bool
}

func parseDockerRunTemplate(value string) (dockerRunTemplate, error) {
	return parseDockerCommand(value, false)
}

func parseDockerCommand(value string, update bool) (dockerRunTemplate, error) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX)).Parse(strings.NewReader(value), "docker-run")
	if err != nil {
		return dockerRunTemplate{}, ErrInvalidContainerConfig
	}
	parsed := dockerRunTemplate{runIndex: -1, imageIndex: -1, update: update}
	for _, stmt := range file.Stmts {
		if err := parsed.appendStatement(stmt, 0); err != nil {
			return dockerRunTemplate{}, err
		}
	}
	if len(parsed.steps) == 0 || !update && parsed.runIndex < 0 {
		return dockerRunTemplate{}, ErrInvalidContainerConfig
	}
	return parsed, nil
}

// POSIX 的 && 和 || 同级且左结合。保留每个简单命令前的运算符，分号与换行开始新列表。
func (parsed *dockerRunTemplate) appendStatement(stmt *syntax.Stmt, operator syntax.BinCmdOperator) error {
	if stmt.Negated || stmt.Background || stmt.Coprocess || stmt.Disown || len(stmt.Redirs) != 0 {
		return ErrInvalidContainerConfig
	}
	if binary, ok := stmt.Cmd.(*syntax.BinaryCmd); ok {
		if binary.Op != syntax.AndStmt && binary.Op != syntax.OrStmt {
			return ErrInvalidContainerConfig
		}
		if err := parsed.appendStatement(binary.X, operator); err != nil {
			return err
		}
		return parsed.appendStatement(binary.Y, binary.Op)
	}
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) != 0 || len(call.Args) == 0 {
		return ErrInvalidContainerConfig
	}
	args := make([]string, 0, len(call.Args))
	for _, word := range call.Args {
		arg, err := dockerCommandWord(word, parsed.update)
		if err != nil || strings.ContainsAny(arg, "\x00\r\n") {
			return ErrInvalidContainerConfig
		}
		args = append(args, arg)
	}
	if args[0] == "" || strings.Contains(args[0], "$") {
		return ErrInvalidContainerConfig
	}
	if parsed.update && len(args) > 2 && args[0] == "docker" && args[1] == "container" {
		args = append(args[:1], args[2:]...)
	}
	managed := args[0] == "docker" && len(args) > 1 && args[1] == "run"
	if managed {
		if parsed.update || parsed.runIndex >= 0 {
			return ErrInvalidContainerConfig
		}
		parsed.runIndex = len(parsed.steps)
		for i, arg := range args {
			if arg == dockerImagePlaceholder {
				if parsed.imageIndex >= 0 {
					return ErrInvalidContainerConfig
				}
				parsed.imageIndex = i
			} else if strings.Contains(arg, "${EDO_") && arg != dockerContainerNamePlaceholder && arg != "--name="+dockerContainerNamePlaceholder {
				return ErrInvalidContainerConfig
			}
		}
		if parsed.imageIndex < 2 || parsed.validateOptions(args) != nil {
			return ErrInvalidContainerConfig
		}
	} else if parsed.update && args[0] == "docker" {
		if !bindOldContainer(args) {
			return ErrInvalidContainerConfig
		}
	} else if args[0] == "docker" && !validDockerCompanion(args) {
		return ErrInvalidContainerConfig
	}
	parsed.steps = append(parsed.steps, dockerCommandStep{operator: operator, arguments: args, managed: managed})
	return nil
}

// 更新前的 Docker 操作只能命中已核实的旧容器。即使命令使用名称，也按不可变 ID 执行。
func bindOldContainer(args []string) bool {
	if len(args) < 3 {
		return validDockerCompanion(args)
	}
	index := len(args) - 1
	switch args[1] {
	case "rm":
		if len(args) != 3 && !(len(args) == 4 && (args[2] == "-f" || args[2] == "--force")) {
			return false
		}
	case "stop", "restart":
		if len(args) > 3 {
			var seconds string
			switch {
			case len(args) == 5 && slices.Contains([]string{"-t", "--time", "--timeout"}, args[2]):
				seconds = args[3]
			case len(args) == 4:
				flag, value, ok := strings.Cut(args[2], "=")
				if !ok || !slices.Contains([]string{"-t", "--time", "--timeout"}, flag) {
					return false
				}
				seconds = value
			}
			if n, err := strconv.Atoi(seconds); err != nil || n < -1 || n > 3600 {
				return false
			}
		}
	case "kill", "start":
		if len(args) != 3 {
			return false
		}
	case "exec", "inspect", "logs", "port", "top", "stats":
		if args[1] == "exec" {
			index = 2
		}
		if args[index] == dockerContainerIDPlaceholder {
			args[index] = dockerContainerNamePlaceholder
		}
		if !validDockerCompanion(args) {
			return false
		}
	default:
		return validDockerCompanion(args)
	}
	if args[index] != dockerContainerIDPlaceholder && args[index] != dockerContainerNamePlaceholder {
		return false
	}
	args[index] = dockerContainerIDPlaceholder
	return true
}

// 附加的 Docker 操作不能切换端点、读取 CLI 所在机器的文件或另起部署容器。
func validDockerCompanion(args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch args[1] {
	case "logs", "inspect", "port", "top", "stats":
		if len(args) < 3 || args[len(args)-1] != dockerContainerNamePlaceholder {
			return false
		}
		// 只接受单个容器，避免 inspect、stats 等命令额外指定其他目标。
		for i := 2; i < len(args)-1; i++ {
			flag, _, inline := strings.Cut(args[i], "=")
			switch flag {
			case "--format", "--tail", "--since", "--until":
				if !inline {
					i++
					if i >= len(args)-1 {
						return false
					}
				}
			case "--no-stream", "--no-trunc", "--timestamps", "-t", "--details", "--follow", "--size":
			default:
				return false
			}
		}
		return true
	case "exec":
		return len(args) >= 4 && args[2] == dockerContainerNamePlaceholder
	case "version", "info":
		return len(args) == 2
	case "network", "volume":
		return len(args) == 4 && (args[2] == "create" || args[2] == "inspect") && !strings.HasPrefix(args[3], "-")
	}
	return false
}

func dockerCommandWord(word *syntax.Word, update bool) (string, error) {
	if word == nil || len(word.Parts) == 0 {
		return "", ErrInvalidContainerConfig
	}
	var value strings.Builder
	for _, part := range word.Parts {
		if err := appendDockerCommandWordPart(&value, part, update); err != nil {
			return "", err
		}
	}
	return value.String(), nil
}

func appendDockerCommandWordPart(value *strings.Builder, part syntax.WordPart, update bool) error {
	switch typed := part.(type) {
	case *syntax.Lit:
		value.WriteString(typed.Value)
	case *syntax.SglQuoted:
		if typed.Dollar {
			return ErrInvalidContainerConfig
		}
		value.WriteString(typed.Value)
	case *syntax.DblQuoted:
		if typed.Dollar {
			return ErrInvalidContainerConfig
		}
		for _, nested := range typed.Parts {
			if err := appendDockerCommandWordPart(value, nested, update); err != nil {
				return err
			}
		}
	case *syntax.ParamExp:
		if typed.Param == nil || typed.Flags != nil || typed.NestedParam != nil || typed.Index != nil ||
			typed.Excl || typed.Length || typed.Width || typed.IsSet || typed.Slice != nil || typed.Repl != nil ||
			typed.Names != 0 || typed.Exp != nil || len(typed.Modifiers) != 0 {
			return ErrInvalidContainerConfig
		}
		switch typed.Param.Value {
		case "EDO_IMAGE":
			value.WriteString(dockerImagePlaceholder)
		case "EDO_CONTAINER_NAME":
			value.WriteString(dockerContainerNamePlaceholder)
		case "EDO_CONTAINER_ID", "EDO_PREVIOUS_IMAGE", "EDO_APPLICATION_ID", "EDO_DEPLOYMENT_ID", "EDO_DEPLOYMENT_TARGET_ID":
			if !update {
				return ErrInvalidContainerConfig
			}
			value.WriteString("${" + typed.Param.Value + "}")
		default:
			return ErrInvalidContainerConfig
		}
	default:
		return ErrInvalidContainerConfig
	}
	return nil
}

func (parsed *dockerRunTemplate) validateOptions(args []string) error {
	for i := 2; i < parsed.imageIndex; i++ {
		flag, value, attached := strings.Cut(args[i], "=")
		if !strings.HasPrefix(flag, "-") || flag == "-" || flag == "--" {
			return ErrInvalidContainerConfig
		}
		// 短开关可组合，遇到带值的选项后，余下内容都是值（如 -v/data:/data）。
		if !strings.HasPrefix(flag, "--") {
			short := args[i][1:]
			for len(short) > 0 && strings.ContainsRune("ditP", rune(short[0])) {
				parsed.hasDetach = parsed.hasDetach || short[0] == 'd'
				short = short[1:]
			}
			if short == "" || strings.HasPrefix(short, "=") {
				continue
			}
			flag = "-" + short[:1]
			attached = len(short) > 1
			value = strings.TrimPrefix(short[1:], "=")
		}
		switch flag {
		case "--init":
			parsed.hasInit = true
			continue
		case "--detach":
			parsed.hasDetach = true
			continue
		case "--privileged", "--interactive", "--tty", "--publish-all", "--read-only", "--no-healthcheck", "--oom-kill-disable", "--sig-proxy", "--disable-content-trust":
			continue
		case "--rm", "--pid", "--ipc", "--uts", "--userns", "--cgroupns", "--device", "--device-cgroup-rule", "--cap-add", "--security-opt", "--runtime", "--gpus", "--sysctl", "--ulimit", "--volumes-from", "--env-file", "--add-host", "--label-file", "--cidfile", "--use-api-socket":
			return ErrInvalidContainerConfig
		}
		if !attached {
			i++
			if i >= parsed.imageIndex {
				return ErrInvalidContainerConfig
			}
			value = args[i]
		}
		switch flag {
		case "--network", "--net":
			if value == "" || strings.HasPrefix(value, "-") {
				return ErrInvalidContainerConfig
			}
			parsed.hasNetwork = true
		case "-v", "--volume", "--mount":
			if value == "" || strings.HasPrefix(value, "-") {
				return ErrInvalidContainerConfig
			}
		case "--name":
			if value != dockerContainerNamePlaceholder || parsed.hasName {
				return ErrInvalidContainerConfig
			}
			parsed.hasName = true
		case "--label", "-l":
			if strings.HasPrefix(strings.ToLower(value), "edo.") {
				return ErrInvalidContainerConfig
			}
		}
	}
	return nil
}

func dockerUpdateCommandArguments(
	template, image, containerName, targetID, deploymentID, applicationID, oldID, oldImage string,
) ([]dockerCommandStep, error) {
	parsed, err := parseDockerCommand(template, true)
	if err != nil || oldID == "" || applicationID == "" || image == "" || containerName == "" {
		return nil, ErrInvalidContainerConfig
	}
	expand := strings.NewReplacer(dockerContainerNamePlaceholder, containerName, dockerImagePlaceholder, image,
		dockerContainerIDPlaceholder, oldID, "${EDO_PREVIOUS_IMAGE}", oldImage, "${EDO_APPLICATION_ID}", applicationID,
		"${EDO_DEPLOYMENT_ID}", deploymentID, "${EDO_DEPLOYMENT_TARGET_ID}", targetID)
	for _, step := range parsed.steps {
		for i, arg := range step.arguments {
			step.arguments[i] = expand.Replace(arg)
		}
	}
	return parsed.steps, nil
}

func dockerRunCommandArguments(
	template, image, imageDisplay, containerName, targetID, deploymentID string,
) ([]dockerCommandStep, error) {
	parsed, err := parseDockerRunTemplate(template)
	if err != nil || strings.TrimSpace(image) == "" || strings.TrimSpace(containerName) == "" ||
		strings.TrimSpace(targetID) == "" || strings.TrimSpace(deploymentID) == "" {
		return nil, ErrInvalidContainerConfig
	}
	for _, step := range parsed.steps {
		for i, arg := range step.arguments {
			arg = strings.ReplaceAll(arg, dockerContainerNamePlaceholder, containerName)
			step.arguments[i] = strings.ReplaceAll(arg, dockerImagePlaceholder, image)
		}
	}
	run := &parsed.steps[parsed.runIndex]
	args := make([]string, 0, len(run.arguments)+14)
	args = append(args, run.arguments[:parsed.imageIndex]...)
	if !parsed.hasInit {
		args = append(args, "--init")
	}
	if !parsed.hasDetach {
		args = append(args, "--detach")
	}
	if !parsed.hasName {
		args = append(args, "--name", containerName)
	}
	if !parsed.hasNetwork {
		args = append(args, "--network", defaultDockerNetwork)
	}
	args = append(args, "--label", "edo.managed=true", "--label", "edo.deployment.target.id="+targetID, "--label", "edo.deployment.id="+deploymentID)
	if imageDisplay = strings.TrimSpace(imageDisplay); imageDisplay != "" {
		args = append(args, "--label", managedImageDisplayLabel+"="+imageDisplay)
	}
	run.arguments = append(args, run.arguments[parsed.imageIndex:]...)
	return parsed.steps, nil
}

// 即使后续命令成功，也不能把跳过或失败的受管容器创建记为成功。
func executeDockerSteps(ctx context.Context, steps []dockerCommandStep, execute func([]string) error) error {
	var last, runErr error
	hasRun := slices.ContainsFunc(steps, func(step dockerCommandStep) bool { return step.managed })
	ran := false
	for i, step := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 更新前命令失败时只能由显式的 || 分支处理，不能让后续普通命令覆盖失败。
		if !hasRun && last != nil && step.operator == 0 {
			return last
		}
		if step.operator == syntax.AndStmt && last != nil || step.operator == syntax.OrStmt && last == nil {
			continue
		}
		last = execute(step.arguments)
		if last != nil {
			last = fmt.Errorf("第 %d 条部署命令失败: %w", i+1, last)
		}
		if step.managed {
			ran, runErr = true, last
		}
		if step.arguments[0] == "exit" {
			break
		}
	}
	if runErr != nil {
		return runErr
	}
	if last != nil {
		return last
	}
	if !ran && hasRun {
		return fmt.Errorf("未执行创建容器的 docker run 命令")
	}
	return ctx.Err()
}

func renderDockerCommand(arguments []string) string {
	quoted := make([]string, len(arguments))
	for index, argument := range arguments {
		quoted[index] = shellQuote(argument)
	}
	return strings.Join(quoted, " ")
}
