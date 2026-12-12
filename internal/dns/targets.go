package dnsmanager

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"go.yaml.in/yaml/v3"
	"gorm.io/gorm"

	"edo/internal/dockerengine"
	"edo/internal/model"
)

type target struct {
	Option
	upstream                       string
	planID, targetID               string
	hostID, service, environmentID string
	local                          bool
	port                           int
}
type port struct {
	service, ip, protocol string
	published             int
}

func publishedPorts(r model.DeploymentRecord) []port {
	var out []port
	if r.DeploymentPlanKind == model.DeploymentPlanDocker {
		for _, p := range r.DockerConfig.PortMappings {
			name := r.WorkloadName
			if name == "" {
				name = "Docker"
			}
			out = append(out, port{name, p.HostIP, p.Protocol, p.HostPort})
		}
		return out
	}
	if r.ComposeYAML == "" {
		return nil
	}
	var doc struct {
		Services map[string]struct{ Ports []yaml.Node }
	}
	if yaml.Unmarshal([]byte(r.ComposeYAML), &doc) != nil {
		return nil
	}
	for service, cfg := range doc.Services {
		if r.ComposeService != "" && service != r.ComposeService {
			continue
		}
		for _, n := range cfg.Ports {
			switch n.Kind {
			case yaml.ScalarNode:
				if len(n.Value) > 100 || strings.ContainsAny(n.Value, "$-") {
					continue
				}
				entries, err := composetypes.ParsePortConfig(n.Value)
				if err != nil {
					continue
				}
				for _, p := range entries {
					number, err := strconv.Atoi(p.Published)
					if err == nil {
						out = append(out, port{service, p.HostIP, p.Protocol, number})
					}
				}
			case yaml.MappingNode:
				var p struct {
					HostIP    string `yaml:"host_ip"`
					Published string
					Protocol  string
				}
				if n.Decode(&p) == nil {
					number, _ := strconv.Atoi(p.Published)
					out = append(out, port{service, p.HostIP, p.Protocol, number})
				}
			}
		}
	}
	return out
}

type RuntimePorts interface {
	CachedDomainPorts(context.Context, *model.DeploymentRecord) ([]dockerengine.ComposeServiceState, bool)
}

func (s *Service) ConfigureRuntimePorts(reader RuntimePorts) { s.runtimePorts = reader }

func (s *Service) stackPorts(ctx context.Context, r *model.DeploymentRecord) ([]port, bool) {
	if s.runtimePorts == nil {
		return nil, false
	}
	services, ok := s.runtimePorts.CachedDomainPorts(ctx, r)
	if !ok {
		return nil, false
	}
	var out []port
	for _, service := range services {
		if service.RunToCompletion {
			continue
		}
		for _, container := range service.Containers {
			if !container.Running {
				continue
			}
			for _, item := range container.Ports {
				_, protocol, _ := strings.Cut(item.ContainerPort, "/")
				number, err := strconv.Atoi(item.HostPort)
				if err == nil {
					out = append(out, port{service.Name, item.HostIP, protocol, number})
				}
			}
		}
	}
	return out, len(out) > 0
}

// 只使用各实例最后一次成功发布的快照。删除实例后不能回退匹配更早的部署。
func (s *Service) deploymentTargets(db *gorm.DB, project, app string, selected *model.ApplicationDomain) ([]target, bool, error) {
	var records []model.DeploymentRecord
	legacy := db.Model(&model.PipelineRun{}).Select("uuid").Where("project_id = ? AND application_id = ?", project, app)
	latest := db.Model(&model.DeploymentRecord{}).Select("max(id)").Where("project_id = ? AND status = ? AND deployment_plan_id <> '' AND pipeline_run_id <> ''", project, model.DeploymentSucceeded).Where("application_id = ? OR (application_id = '' AND pipeline_run_id IN (?))", app, legacy).Group("target_id, deployment_plan_id")
	if selected != nil && selected.SourcePlanID != "" {
		latest = latest.Where("deployment_plan_id = ? AND target_id = ?", selected.SourcePlanID, selected.SourceTargetID)
	}
	q := db.Select("uuid", "project_id", "department_id", "updated_at", "runtime_id", "platform", "host_id", "target_id", "target_name", "deployment_plan_id", "deployment_plan_kind", "compose_yaml", "compose_service", "docker_config", "workload_name", "environment_id", "pipeline_run_id", "workflow_node_id").Where("id IN (?) AND runtime_deleted_at IS NULL", latest)
	if selected != nil && selected.WorkflowID != "" {
		// 先找当前实例，再核对其来源。先按任务筛选会误认已被其他发布覆盖的旧部署。
		q = q.Where("application_id = ? AND department_id = ? AND workflow_node_id = ?", app, selected.DepartmentID, selected.DeployNodeID)
		if selected.DeploymentID != "" {
			q = q.Where("uuid = ? AND pipeline_run_id = ?", selected.DeploymentID, selected.PipelineRunID)
		} else {
			runs := db.Model(&model.PipelineRun{}).Select("uuid").Where("project_id = ? AND application_id = ? AND workflow_id = ?", project, app, selected.WorkflowID)
			q = q.Where("pipeline_run_id IN (?) AND environment_id = ?", runs, selected.SourceEnvironmentID)
		}
	}
	if err := q.Find(&records).Error; err != nil {
		return nil, false, err
	}
	strict := selected != nil && selected.WorkflowID != "" && selected.DeploymentID != ""
	if strict && (len(records) != 1 || records[0].HostID == "") {
		return nil, false, ErrTaskDeployment
	}
	ids := make([]string, 0, len(records))
	for _, r := range records {
		if r.HostID != "" {
			ids = append(ids, r.HostID)
		}
	}
	if len(ids) == 0 {
		return nil, false, nil
	}
	var hosts []model.Host
	if err := db.Select("uuid", "name", "address", "mode", "is_builtin").Where("uuid IN ? AND is_active = ? AND (project_id = ? OR is_builtin = ?)", ids, true, project, true).Find(&hosts).Error; err != nil {
		return nil, false, err
	}
	index := map[string]model.Host{}
	for _, h := range hosts {
		index[h.ID] = h
	}
	var out []target
	incomplete := false
	seen := map[string]bool{}
	for _, r := range records {
		h, ok := index[r.HostID]
		if r.HostID == "" {
			continue
		}
		if !ok {
			if strict {
				return nil, false, ErrTaskDeployment
			}
			incomplete = true
			continue
		}
		local := h.Mode == model.HostModeLocal && h.IsBuiltin
		if !local && (h.Mode != model.HostModeSSH || h.Address == "") {
			continue
		}
		ports := publishedPorts(r)
		if r.DeploymentPlanKind == model.DeploymentPlanComposeStack {
			r.ApplicationID = app
			ports, ok = s.stackPorts(db.Statement.Context, &r)
			if !ok {
				incomplete = true
				continue
			}
		}
		for _, p := range ports {
			if p.published < 1 || p.published > 65535 || p.protocol != "" && !strings.EqualFold(p.protocol, "tcp") {
				continue
			}
			if p.ip != "" && p.ip != "0.0.0.0" && p.ip != "::" && p.ip != h.Address {
				continue
			}
			id := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s/%s/%s/%s/%d", r.TargetID, r.DeploymentPlanID, h.ID, p.service, p.published)))
			if seen[id] {
				continue
			}
			seen[id] = true
			name := fmt.Sprintf("%s · %s · %s:%d", r.TargetName, h.Name, p.service, p.published)
			out = append(out, target{Option: Option{ID: id, Name: name}, planID: r.DeploymentPlanID, targetID: r.TargetID, hostID: h.ID, service: p.service, environmentID: r.EnvironmentID, upstream: "http://" + net.JoinHostPort(h.Address, strconv.Itoa(p.published)), local: local, port: p.published})
		}
	}
	slices.SortFunc(out, func(a, b target) int { return cmp.Compare(a.Name, b.Name) })
	return out, incomplete, nil
}

func selectTarget(options []target, id string, p model.DomainRegistrationPolicy) (target, bool) {
	if id == "" && len(options) != 1 {
		return target{}, false
	}
	for _, t := range options {
		if id != "" && id != t.ID {
			continue
		}
		if t.local {
			if p.LocalUpstreamHost == "" {
				return target{}, false
			}
			t.upstream = "http://" + net.JoinHostPort(p.LocalUpstreamHost, strconv.Itoa(t.port))
		}
		return t, true
	}
	return target{}, false
}
