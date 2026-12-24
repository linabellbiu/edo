package projectresource

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

const PermissionRead = access.PermissionProjectResourceRead
const PermissionAssign = access.PermissionProjectResourceAssign

var (
	ErrInvalid     = errors.New("请选择有效的项目资源并重新读取关联信息")
	ErrNotFound    = errors.New("项目资源不存在或无权访问")
	ErrForbidden   = errors.New("没有管理此项目资源关联的权限")
	ErrConflict    = errors.New("资源关联已变化，请刷新后重新确认")
	ErrUnavailable = errors.New("项目资源暂时无法读取或更新，请稍后重试")
)

type Query struct {
	Kind, Search   string
	Page, PageSize int
	IncludeRemoved bool
}
type Kind struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Count int64  `json:"count"`
}
type Item struct {
	Kind           string `json:"kind"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	OwnerProjectID string `json:"owner_project_id"`
	Association    string `json:"association"`
	Revision       string `json:"revision"`
	CanChange      bool   `json:"can_change"`
}
type Catalog struct {
	ProjectID   string   `json:"project_id"`
	Kinds       []Kind   `json:"kinds"`
	Resources   []Item   `json:"resources"`
	Total       int64    `json:"total"`
	Page        int      `json:"page"`
	PageSize    int      `json:"page_size"`
	Permissions []string `json:"permissions"`
}
type Change struct {
	ProjectID, Kind, ResourceID, OwnerProjectID string
	BeforeAssociation, AfterAssociation         string
	ApplicationID, RemovedAssignmentID          string
}
type Input struct {
	Associated bool
	Revision   string
	Audit      func(*gorm.DB, Change) error
}
type Service struct {
	db     *gorm.DB
	access *access.Service
	logger *slog.Logger
}

func New(db *gorm.DB, permissions *access.Service, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{db, permissions, logger}
}

type resourceRow struct {
	Kind, ID, Name, OwnerProjectID, Association, ExclusionID, AssignmentID string
	AssignmentRevision                                                     uint64
}

func (r resourceRow) item(projectID string, change bool) Item {
	data, _ := json.Marshal([]any{projectID, r.Kind, r.ID, r.OwnerProjectID, r.Association, r.ExclusionID, r.AssignmentID, r.AssignmentRevision})
	sum := sha256.Sum256(data)
	return Item{r.Kind, r.ID, r.Name, r.OwnerProjectID, r.Association, hex.EncodeToString(sum[:]), change}
}
func validID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}
func (s *Service) fail(ctx context.Context, operation, projectID, kind, id string, err error) error {
	s.logger.WarnContext(ctx, "项目资源操作未完成", "operation", operation, "project_id", projectID, "resource_kind", kind, "resource_id", id, "err", err)
	for _, known := range []error{ErrInvalid, ErrNotFound, ErrForbidden, ErrConflict} {
		if errors.Is(err, known) {
			return known
		}
	}
	if errors.Is(err, access.ErrAccessDelegationDenied) || errors.Is(err, access.ErrProjectNotFound) {
		return ErrForbidden
	}
	return ErrUnavailable
}

type resourceAuthorization struct {
	actor     model.User
	canChange bool
}

func (s *Service) authorize(ctx context.Context, tx *gorm.DB, projectID string, actor *model.User, permission string, lockProject bool) (context.Context, *resourceAuthorization, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if actor == nil || actor.ID == "" || scope.UserID != actor.ID || scope.ProjectID != projectID || s.access == nil || !validID(projectID) {
		return nil, nil, ErrForbidden
	}
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, AllDepartments: true})
	var project model.Project
	query := tx.WithContext(neutral)
	if lockProject {
		// 写事务锁定项目并复核有效状态和操作权限。
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.First(&project, "uuid = ?", projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	if !project.IsActive {
		return nil, nil, ErrNotFound
	}
	departmentID := project.DepartmentID
	isDefault := project.ID == database.GlobalDefaultProjectID()
	if isDefault {
		departmentID = actor.DepartmentID
	}
	scoped := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, ProjectID: project.ID, DepartmentID: departmentID, AllDepartments: actor.IsSuperuser})
	current, err := access.FreshPlatformPermissions(tx, scoped, actor.ID)
	if err != nil {
		return nil, nil, err
	}
	if current.User.AuthVersion != actor.AuthVersion || current.User.IsSuperuser != actor.IsSuperuser || current.User.DepartmentID != actor.DepartmentID || !current.Permissions[permission] {
		return nil, nil, ErrForbidden
	}
	canChange := current.Permissions[PermissionAssign] && (!isDefault || current.User.IsSuperuser)
	if permission == PermissionAssign && !canChange {
		return nil, nil, ErrForbidden
	}
	// 所属部门不等于项目授权，写事务中也要复核个人直授、部门继承和默认项目兜底。
	if !current.User.IsSuperuser {
		var count int64
		if err := database.EffectiveProjectMembers(tx.WithContext(neutral)).Where("project_id = ? AND user_id = ?", project.ID, actor.ID).Count(&count).Error; err != nil {
			return nil, nil, err
		}
		if count == 0 {
			return nil, nil, ErrForbidden
		}
	}
	allowed, err := s.access.HasCasbinPermission(scoped, &current.User, permission)
	if err != nil {
		return nil, nil, err
	}
	if !allowed {
		return nil, nil, ErrForbidden
	}
	return scoped, &resourceAuthorization{actor: current.User, canChange: canChange}, nil
}

func catalogSQL(ctx context.Context, projectID string, includeRemoved bool) (string, []any) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	defaultID := database.GlobalDefaultProjectID()
	// 全局项目可拥有不同部门的资源，超管可查看项目下所有部门的原有记录。
	ownerDepartment := " AND (owner_project.department_id = r.department_id OR owner_project.uuid = ?)"
	if scope.AllDepartments {
		ownerDepartment = ""
	}
	queries := make([]string, 0, len(definitions))
	args := []any{}
	for _, d := range definitions {
		selectSQL := "SELECT '" + d.kind + "' AS kind, r.uuid AS id, " + d.name + " AS name, r.project_id AS owner_project_id, CASE WHEN x.is_removed = ? THEN 'removed' WHEN r.project_id = ? THEN 'owned' ELSE 'assigned' END AS association, COALESCE(x.uuid,'') AS exclusion_id, "
		if d.kind == "application" {
			selectSQL += "COALESCE(a.uuid,'') AS assignment_id, r.assignment_revision AS assignment_revision "
		} else {
			selectSQL += "'' AS assignment_id, 0 AS assignment_revision "
		}
		selectSQL += "FROM " + d.table + " r JOIN projects owner_project ON owner_project.uuid = r.project_id" + ownerDepartment + " AND owner_project.is_active = TRUE LEFT JOIN project_resource_exclusions x ON x.project_id = ? AND x.resource_kind = '" + d.kind + "' AND x.resource_id = r.uuid "
		args = append(args, true, projectID)
		if !scope.AllDepartments {
			args = append(args, defaultID)
		}
		args = append(args, projectID)
		if d.kind == "application" {
			selectSQL += "LEFT JOIN application_project_assignments a ON a.application_id = r.uuid AND a.target_project_id = ? "
			args = append(args, projectID)
			selectSQL += "WHERE (r.project_id = ? OR a.uuid IS NOT NULL) "
			args = append(args, projectID)
		} else {
			selectSQL += "WHERE r.project_id = ? "
			args = append(args, projectID)
		}
		// Raw UNION 不经过 GORM 部门过滤；全局兜底不能泄露其他部门资源。
		if !scope.AllDepartments && (d.kind != "application" || projectID == defaultID) {
			selectSQL += "AND r.department_id = ? "
			args = append(args, scope.DepartmentID)
		}
		if d.soft {
			selectSQL += "AND r.deleted_at IS NULL "
		}
		if !includeRemoved {
			selectSQL += "AND (x.uuid IS NULL OR x.is_removed = ?) "
			args = append(args, false)
		}
		queries = append(queries, selectSQL)
	}
	return strings.Join(queries, " UNION ALL "), args
}
func (s *Service) List(ctx context.Context, projectID string, actor *model.User, input Query) (result Catalog, err error) {
	result = Catalog{ProjectID: projectID, Kinds: []Kind{}, Resources: []Item{}, Permissions: []string{}, Page: input.Page, PageSize: input.PageSize}
	defer func() {
		if err != nil {
			err = s.fail(ctx, "project_resources_list", projectID, input.Kind, "", err)
		}
	}()
	if !validID(projectID) || len(input.Search) > 256 || input.Page > 1000000 {
		return result, ErrInvalid
	}
	if input.Kind != "" {
		if _, ok := findDefinition(input.Kind); !ok {
			return result, ErrInvalid
		}
	}
	if result.Page < 1 {
		result.Page = 1
	}
	if !slices.Contains([]int{10, 20, 50, 100}, result.PageSize) {
		result.PageSize = 10
	}
	scoped, current, err := s.authorize(ctx, s.db, projectID, actor, PermissionRead, false)
	if err != nil {
		return result, err
	}
	result.Permissions = append(result.Permissions, PermissionRead)
	canChange := current.canChange
	if canChange {
		canChange, err = s.access.HasCasbinPermission(scoped, &current.actor, PermissionAssign)
		if err != nil {
			return result, err
		}
		if canChange {
			result.Permissions = append(result.Permissions, PermissionAssign)
		}
	}
	union, args := catalogSQL(scoped, projectID, input.IncludeRemoved)
	outer := "SELECT * FROM (" + union + ") project_resources"
	var counts []struct {
		Kind  string
		Count int64
	}
	if err = s.db.WithContext(scoped).Raw("SELECT kind, count(*) AS count FROM ("+union+") project_resources GROUP BY kind", args...).Scan(&counts).Error; err != nil {
		return result, err
	}
	byKind := map[string]int64{}
	for _, count := range counts {
		byKind[count.Kind] = count.Count
	}
	for _, d := range definitions {
		result.Kinds = append(result.Kinds, Kind{d.kind, d.label, byKind[d.kind]})
	}
	where := []string{"1 = 1"}
	queryArgs := slices.Clone(args)
	if input.Kind != "" {
		where = append(where, "kind = ?")
		queryArgs = append(queryArgs, input.Kind)
	}
	if search := strings.TrimSpace(input.Search); search != "" {
		where = append(where, "LOWER(name) LIKE ?")
		queryArgs = append(queryArgs, "%"+strings.ToLower(search)+"%")
	}
	filtered := outer + " WHERE " + strings.Join(where, " AND ")
	if err = s.db.WithContext(scoped).Raw("SELECT count(*) FROM ("+filtered+") counted", queryArgs...).Scan(&result.Total).Error; err != nil {
		return result, err
	}
	queryArgs = append(queryArgs, result.PageSize, (result.Page-1)*result.PageSize)
	var rows []resourceRow
	if err = s.db.WithContext(scoped).Raw(filtered+" ORDER BY name, kind, id LIMIT ? OFFSET ?", queryArgs...).Scan(&rows).Error; err != nil {
		return result, err
	}
	for _, row := range rows {
		result.Resources = append(result.Resources, row.item(projectID, canChange))
	}
	return result, nil
}

func (s *Service) SetAssociation(ctx context.Context, projectID, kind, id string, actor *model.User, input Input) (item Item, change Change, err error) {
	defer func() {
		if err != nil {
			err = s.fail(ctx, "project_resource_association", projectID, kind, id, err)
		}
	}()
	d, ok := findDefinition(kind)
	if !ok || !validID(projectID) || !validID(id) || len(input.Revision) != 64 {
		return item, change, ErrInvalid
	}
	if input.Audit == nil {
		return item, change, ErrForbidden
	}
	if _, _, err = s.authorize(ctx, s.db, projectID, actor, PermissionAssign, false); err != nil {
		return item, change, err
	}
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{AllDepartments: true})
	if actor != nil {
		neutral = database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, AllDepartments: true})
	}
	err = s.db.WithContext(neutral).Transaction(func(tx *gorm.DB) error {
		// 与应用分配共用准确资源行锁，SQLite 也先取得写锁；不修改业务字段。
		lock := tx.Table(d.table).Where("uuid = ?", id)
		if kind == "application" {
			lock = lock.Where("(project_id = ? OR uuid IN (SELECT application_id FROM application_project_assignments WHERE target_project_id = ?))", projectID, projectID)
		} else {
			lock = lock.Where("project_id = ?", projectID)
		}
		if d.soft {
			lock = lock.Where("deleted_at IS NULL")
		}
		locked := lock.UpdateColumn("uuid", gorm.Expr("uuid"))
		if locked.Error != nil {
			return locked.Error
		}
		scoped, current, e := s.authorize(ctx, tx, projectID, actor, PermissionAssign, true)
		if e != nil {
			return e
		}
		union, args := catalogSQL(scoped, projectID, true)
		args = append(args, kind, id)
		var row resourceRow
		if e = tx.Raw("SELECT * FROM ("+union+") project_resources WHERE kind = ? AND id = ?", args...).Take(&row).Error; e != nil {
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return e
		}
		item = row.item(projectID, true)
		if input.Revision != item.Revision {
			return ErrConflict
		}
		change = Change{ProjectID: projectID, Kind: kind, ResourceID: id, OwnerProjectID: row.OwnerProjectID, BeforeAssociation: row.Association, AfterAssociation: row.Association}
		if kind == "application" {
			change.ApplicationID = id
		}
		if row.OwnerProjectID != projectID {
			if kind != "application" || row.AssignmentID == "" || input.Associated {
				return ErrInvalid
			}
			deleted := tx.Where("uuid = ? AND application_id = ? AND target_project_id = ?", row.AssignmentID, id, projectID).Delete(&model.ApplicationProjectAssignment{})
			if deleted.Error != nil {
				return deleted.Error
			}
			if deleted.RowsAffected != 1 {
				return ErrConflict
			}
			updated := tx.Model(&model.Application{}).Where("uuid = ? AND assignment_revision = ?", id, row.AssignmentRevision).UpdateColumn("assignment_revision", gorm.Expr("assignment_revision + 1"))
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return ErrConflict
			}
			change.RemovedAssignmentID = row.AssignmentID
			change.AfterAssociation = "removed"
			item.Association = "removed"
			item.Revision = ""
		} else {
			desired := !input.Associated
			if desired != (row.Association == "removed") {
				exclusion := model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: projectID, ResourceKind: kind, ResourceID: id, IsRemoved: desired, CreatedBy: current.actor.ID, CreatedAt: time.Now().UTC()}
				if row.ExclusionID == "" {
					if e = tx.Create(&exclusion).Error; e != nil {
						return e
					}
				} else {
					update := tx.Model(&model.ProjectResourceExclusion{}).Where("uuid = ? AND project_id = ? AND resource_kind = ? AND resource_id = ?", row.ExclusionID, projectID, kind, id).Select("uuid", "is_removed", "created_by", "created_at").Updates(&exclusion)
					if update.Error != nil {
						return update.Error
					}
					if update.RowsAffected != 1 {
						return ErrConflict
					}
				}
				row.ExclusionID = exclusion.ID
				row.Association = "owned"
				if desired {
					row.Association = "removed"
				}
				item = row.item(projectID, true)
			}
			change.AfterAssociation = item.Association
		}
		if e = input.Audit(tx.WithContext(ctx), change); e != nil {
			return e
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return item, change, err
}

// IsAssociated 只复核已经鉴权的准确资源入口，不授予资源本身或原项目的访问权限。
func (s *Service) IsAssociated(ctx context.Context, projectID, kind, id string) (associated bool, err error) {
	if _, ok := findDefinition(kind); !ok || projectID == "" || id == "" {
		return false, s.fail(ctx, "project_resource_association_check", projectID, kind, id, ErrInvalid)
	}
	var count int64
	err = s.db.WithContext(ctx).Model(&model.ProjectResourceExclusion{}).Where("project_id = ? AND resource_kind = ? AND resource_id = ? AND is_removed = ?", projectID, kind, id, true).Count(&count).Error
	if err != nil {
		return false, s.fail(ctx, "project_resource_association_check", projectID, kind, id, err)
	}
	return count == 0, nil
}
