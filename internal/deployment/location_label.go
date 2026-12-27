package deployment

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/model"
)

var (
	ErrInvalidLocationLabel  = errors.New("部署位置名称最多 40 个字符，不能包含换行或控制字符")
	ErrLocationLabelConflict = errors.New("部署位置名称已变更，请刷新后重试")
	ErrLocationLabelSave     = errors.New("保存部署位置名称失败，请稍后重试")
)

// 同一位置重新发布或回退后沿用名称。实际目标变化后不能继承原名称。
func (r *LocationRecord) locationLabelID() string {
	fields := []string{
		"edo.deployment.location", r.ProjectID, r.DepartmentID, r.ApplicationID,
		r.DeploymentPlanID, r.TargetID, string(r.DeploymentPlanKind), string(r.Platform),
		r.EnvironmentID, r.HostID, r.RuntimeID, r.Namespace, r.WorkloadName, r.ContainerName,
		r.ComposeService, r.LocationDirectory,
	}
	if r.DeploymentPlanKind == model.DeploymentPlanComposeStack {
		fields = append(fields, r.ComposeProject)
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(strings.Join(fields, "\x00"))).String()
}

func (s *Service) attachLocationLabels(ctx context.Context, rows []LocationRecord) error {
	byID := make(map[string][]int, len(rows))
	var ids []string
	for i := range rows {
		id := rows[i].locationLabelID()
		if _, found := byID[id]; !found {
			ids = append(ids, id)
		}
		byID[id] = append(byID[id], i)
	}
	for batch := range slices.Chunk(ids, 500) {
		var labels []model.DeploymentLocationLabel
		if err := s.db.WithContext(ctx).Where("uuid IN ?", batch).Find(&labels).Error; err != nil {
			return err
		}
		for _, item := range labels {
			for _, index := range byID[item.ID] {
				row := &rows[index]
				if item.ApplicationID == row.ApplicationID && item.ProjectID == row.ProjectID && item.DepartmentID == row.DepartmentID {
					row.LocationLabel = item.Label
				}
			}
		}
	}
	return nil
}

func validLocationLabel(value string) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(strings.TrimSpace(value)) <= 40 &&
		!strings.ContainsFunc(value, func(r rune) bool {
			return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
		})
}

// SetLocationLabel 仅变更共享展示名称。锁定当前成功记录也能串行化首次命名时的并发写入。
func (s *Service) SetLocationLabel(ctx context.Context, deploymentID, label, previousLabel string) error {
	const operation = "deployment_location_label"
	if err := s.requireReadScope(ctx, operation); err != nil {
		return err
	}
	if !validLocationLabel(label) || !validLocationLabel(previousLabel) {
		s.logger.WarnContext(ctx, "部署位置名称无效", "operation", operation, "deployment_id", deploymentID, "err", ErrInvalidLocationLabel)
		return ErrInvalidLocationLabel
	}
	label, previousLabel = strings.TrimSpace(label), strings.TrimSpace(previousLabel)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		service := s.WithTransaction(tx)
		record, err := service.loadCurrentDeployment(ctx, deploymentID, true)
		if err != nil {
			return err
		}
		var app model.Application
		result := tx.Select("uuid").Where("uuid = ? AND project_id = ? AND department_id = ?",
			record.ApplicationID, record.ProjectID, record.DepartmentID).Limit(1).Find(&app)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 || record.TargetID == "" {
			return ErrDeploymentNotFound
		}
		rows := []LocationRecord{{DeploymentRecord: *record, LocationDirectory: record.WorkingDirectory}}
		if record.DeploymentPlanKind == model.DeploymentPlanComposeStack {
			if err := service.attachLocationNames(ctx, rows); err != nil {
				return err
			}
		}
		id := rows[0].locationLabelID()
		var item model.DeploymentLocationLabel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("uuid = ? AND application_id = ? AND project_id = ? AND department_id = ?",
				id, record.ApplicationID, record.ProjectID, record.DepartmentID).Limit(1).Find(&item).Error; err != nil {
			return err
		}
		// 在 Go 中精确比较，避免数据库排序规则把大小写不同的旧名称视为相同。
		if item.Label != previousLabel {
			return ErrLocationLabelConflict
		}
		switch {
		case label == item.Label:
			return nil
		case label == "":
			return tx.Delete(&item).Error
		case item.ID == "":
			return tx.Create(&model.DeploymentLocationLabel{
				ID: id, ProjectID: record.ProjectID, DepartmentID: record.DepartmentID,
				ApplicationID: record.ApplicationID, Label: label,
			}).Error
		default:
			return tx.Model(&item).Update("label", label).Error
		}
	})
	if err == nil {
		return nil
	}
	for _, expected := range []error{ErrDeploymentNotFound, ErrDeploymentNotCurrent, ErrRuntimeInstanceRemoved, ErrLocationLabelConflict} {
		if errors.Is(err, expected) {
			s.logger.WarnContext(ctx, "无法修改部署位置名称", "operation", operation, "deployment_id", deploymentID, "err", err)
			return expected
		}
	}
	s.logger.ErrorContext(ctx, "保存部署位置名称失败", "operation", operation, "deployment_id", deploymentID, "err", err)
	return ErrLocationLabelSave
}
