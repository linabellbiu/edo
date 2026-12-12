package applicationassignment

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

var (
	ErrInvalid   = errors.New("请选择有效的项目并重新读取应用分配")
	ErrNotFound  = errors.New("应用不存在或不属于当前项目")
	ErrForbidden = errors.New("需要应用所属项目和新增目标项目的应用分配权限")
	ErrConflict  = errors.New("应用分配已变化，请刷新后重试")
)

type Project struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	DepartmentName string `json:"department_name"`
	Assignable     bool   `json:"assignable"`
	IsDefault      bool   `json:"is_default"`
	DepartmentID   string `json:"-"`
}

type Application struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	OwnerProject Project `json:"owner_project"`
}

type Snapshot struct {
	Application        Application `json:"application"`
	AssignedProjectIDs []string    `json:"assigned_project_ids"`
	Projects           []Project   `json:"projects"`
	Revision           string      `json:"revision"`
}

type Change struct {
	ApplicationID     string
	OwnerProject      Project
	BeforeProjectIDs  []string
	AfterProjectIDs   []string
	AddedProjectIDs   []string
	RemovedProjectIDs []string
	AffectedProjects  []Project
}

type Input struct {
	ProjectIDs []string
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
	return &Service{db: db, access: permissions, logger: logger}
}

func (s *Service) Get(ctx context.Context, applicationID string, actor *model.User) (Snapshot, error) {
	result, _, err := s.run(ctx, applicationID, actor, nil)
	return result, err
}

func (s *Service) Set(ctx context.Context, applicationID string, actor *model.User, input Input) (Snapshot, Change, error) {
	return s.run(ctx, applicationID, actor, &input)
}

func (s *Service) run(ctx context.Context, applicationID string, actor *model.User, input *Input) (result Snapshot, change Change, err error) {
	scope, scoped := database.DepartmentScopeFromContext(ctx)
	defer func() {
		if err != nil {
			s.logger.WarnContext(ctx, "应用项目分配未完成", "operation", "application_project_assignments", "application_id", applicationID,
				"access_project_id", scope.ProjectID, "actor_id", scope.UserID, "write", input != nil, "err", err)
		}
	}()
	if !scoped || actor == nil || scope.UserID != actor.ID || scope.ProjectID == "" || scope.DepartmentID == "" || s.access == nil {
		return result, change, ErrForbidden
	}
	if parsed, parseErr := uuid.Parse(applicationID); parseErr != nil || parsed.String() != applicationID {
		return result, change, ErrInvalid
	}
	if input != nil {
		if input.ProjectIDs == nil || len(input.ProjectIDs) > 100 || len(input.Revision) != 64 {
			return result, change, ErrInvalid
		}
		if input.Audit == nil {
			return result, change, ErrForbidden
		}
		input.ProjectIDs = slices.Clone(input.ProjectIDs)
		slices.Sort(input.ProjectIDs)
		for index, id := range input.ProjectIDs {
			parsed, parseErr := uuid.Parse(id)
			if parseErr != nil || parsed.String() != id || index > 0 && id == input.ProjectIDs[index-1] {
				return result, change, ErrInvalid
			}
		}
	}
	var options []*sql.TxOptions
	if input != nil {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lookupContext := ctx
		if actor.IsSuperuser {
			// 旧身份仅扩大准确应用的定位范围，所有读取和写入仍须在下方复核数据库身份。
			lookupContext = database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, AllDepartments: true})
		}
		lookup := tx.WithContext(lookupContext)
		if input != nil {
			// 只锁准确应用，SQLite 在读取关联前也必须取得写锁。
			locked := lookup.Model(&model.Application{}).Where("uuid = ?", applicationID).
				UpdateColumn("assignment_revision", gorm.Expr("assignment_revision"))
			if locked.Error != nil {
				return locked.Error
			}
		}
		var app model.Application
		if err := lookup.Where("uuid = ?", applicationID).First(&app).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		ownerContext := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, ProjectID: app.ProjectID, DepartmentID: app.DepartmentID})
		current, err := access.FreshProjectPermissions(tx, ownerContext, actor.ID, app.ProjectID)
		if err != nil {
			if errors.Is(err, access.ErrAccessDelegationDenied) {
				return ErrForbidden
			}
			return err
		}
		if current.User.AuthVersion != actor.AuthVersion || current.User.DepartmentID != actor.DepartmentID || current.User.IsSuperuser != actor.IsSuperuser || !current.Permissions[access.PermissionApplicationAssign] {
			return ErrForbidden
		}
		if !current.User.IsSuperuser && (app.ProjectID != scope.ProjectID || app.DepartmentID != scope.DepartmentID) {
			return ErrNotFound
		}
		if input != nil && slices.Contains(input.ProjectIDs, app.ProjectID) {
			return ErrInvalid
		}
		allowed, err := s.access.HasCasbinPermission(ownerContext, &current.User, access.PermissionApplicationAssign)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrForbidden
		}
		tx = tx.WithContext(ownerContext)
		var assignments []model.ApplicationProjectAssignment
		query := tx.Where("application_id = ?", app.ID).Order("target_project_id")
		if input != nil {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Find(&assignments).Error; err != nil {
			return err
		}
		if input != nil && len(input.ProjectIDs) > 0 {
			// 与项目删除共用项目行锁；按编号批量锁定，不能在校验后留下悬空分配。
			neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, AllDepartments: true})
			var targets []model.Project
			if err := tx.WithContext(neutral).Select("uuid", "is_active").Where("uuid IN ?", input.ProjectIDs).
				Order("uuid").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&targets).Error; err != nil {
				return err
			}
			if len(targets) != len(input.ProjectIDs) {
				return ErrInvalid
			}
			for _, target := range targets {
				if !target.IsActive {
					return ErrInvalid
				}
			}
		}
		result, err = s.snapshot(ownerContext, tx, app, current.User, assignments)
		if err != nil || input == nil {
			return err
		}
		if input.Revision != result.Revision {
			return ErrConflict
		}
		change = Change{ApplicationID: app.ID, OwnerProject: result.Application.OwnerProject,
			BeforeProjectIDs: slices.Clone(result.AssignedProjectIDs), AfterProjectIDs: slices.Clone(input.ProjectIDs),
			AddedProjectIDs: []string{}, RemovedProjectIDs: []string{}}
		existing := make(map[string]model.ApplicationProjectAssignment, len(assignments))
		for _, item := range assignments {
			existing[item.TargetProjectID] = item
		}
		projects := make(map[string]Project, len(result.Projects))
		for _, item := range result.Projects {
			projects[item.ID] = item
		}
		for _, id := range input.ProjectIDs {
			if _, found := existing[id]; found {
				continue
			}
			if !projects[id].Assignable {
				return ErrForbidden
			}
			change.AddedProjectIDs = append(change.AddedProjectIDs, id)
		}
		kept := make([]model.ApplicationProjectAssignment, 0, len(input.ProjectIDs))
		for _, item := range assignments {
			if slices.Contains(input.ProjectIDs, item.TargetProjectID) {
				kept = append(kept, item)
			} else {
				change.RemovedProjectIDs = append(change.RemovedProjectIDs, item.TargetProjectID)
			}
		}
		if len(change.RemovedProjectIDs) > 0 {
			if err := tx.Where("application_id = ? AND target_project_id IN ?", app.ID, change.RemovedProjectIDs).Delete(&model.ApplicationProjectAssignment{}).Error; err != nil {
				return err
			}
		}
		added := make([]model.ApplicationProjectAssignment, 0, len(change.AddedProjectIDs))
		for _, id := range change.AddedProjectIDs {
			added = append(added, model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: app.ID, TargetProjectID: id, CreatedBy: actor.ID, CreatedAt: time.Now().UTC()})
		}
		if len(added) > 0 {
			if err := tx.Create(&added).Error; err != nil {
				return err
			}
		}
		kept = append(kept, added...)
		if len(change.AddedProjectIDs) > 0 || len(change.RemovedProjectIDs) > 0 {
			updated := tx.Model(&model.Application{}).
				Where("uuid = ? AND project_id = ? AND department_id = ? AND assignment_revision = ?", app.ID, app.ProjectID, app.DepartmentID, app.AssignmentRevision).
				UpdateColumn("assignment_revision", gorm.Expr("assignment_revision + 1"))
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return ErrConflict
			}
			app.AssignmentRevision++
		}
		for _, id := range append(slices.Clone(change.BeforeProjectIDs), change.AddedProjectIDs...) {
			project := projects[id]
			if project.IsDefault {
				project.DepartmentID = app.DepartmentID
			}
			change.AffectedProjects = append(change.AffectedProjects, project)
		}
		if err := input.Audit(tx.WithContext(ctx), change); err != nil {
			return err
		}
		result, err = s.snapshot(ownerContext, tx, app, current.User, kept)
		return err
	}, options...)
	return result, change, err
}

func (s *Service) snapshot(ctx context.Context, tx *gorm.DB, app model.Application, actor model.User, assignments []model.ApplicationProjectAssignment) (Snapshot, error) {
	result := Snapshot{Application: Application{ID: app.ID, Name: app.Name}, AssignedProjectIDs: []string{}, Projects: []Project{}}
	slices.SortFunc(assignments, func(a, b model.ApplicationProjectAssignment) int {
		return cmp.Compare(a.TargetProjectID, b.TargetProjectID)
	})
	for _, item := range assignments {
		result.AssignedProjectIDs = append(result.AssignedProjectIDs, item.TargetProjectID)
	}
	// 跨项目读取仅限已验证操作者的候选项目及该应用现有授权，不能扩大业务资源查询范围。
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, AllDepartments: true})
	query := tx.WithContext(neutral).Table("projects AS p").Joins("LEFT JOIN departments AS d ON d.uuid = p.department_id")
	if err := query.Session(&gorm.Session{}).Select("p.uuid AS id, p.name, p.department_id, p.is_default, d.name AS department_name").
		Where("p.uuid = ? AND (p.department_id = ? OR p.is_default = ?) AND p.is_active = ? AND d.is_active = ?", app.ProjectID, app.DepartmentID, true, true, true).
		Take(&result.Application.OwnerProject).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, ErrForbidden
		}
		return result, err
	}
	if result.Application.OwnerProject.IsDefault {
		result.Application.OwnerProject.DepartmentID = app.DepartmentID
	}
	predicate := "p.is_active = ? AND d.is_active = ?"
	args := []any{true, true}
	if !actor.IsSuperuser {
		predicate += " AND p.is_default = ? AND p.department_id = ? AND p.uuid IN (?)"
		memberships := database.EffectiveProjectMembers(tx.WithContext(neutral)).Select("project_id").Where("user_id = ?", actor.ID)
		args = append(args, false, actor.DepartmentID, memberships)
	}
	whereArgs := append(slices.Clone(args), result.AssignedProjectIDs)
	if err := query.Session(&gorm.Session{}).
		Select("p.uuid AS id, p.name, p.department_id, p.is_default, d.name AS department_name, ("+predicate+") AS assignable", args...).
		Where("p.uuid <> ?", app.ProjectID).Where("("+predicate+") OR p.uuid IN ?", whereArgs...).Order("p.name, p.uuid").Find(&result.Projects).Error; err != nil {
		return result, err
	}
	// 角色和个人例外统一由 access 批量计算，不随项目数量逐项读取授权。
	sets := map[string]map[string]bool{}
	if !actor.IsSuperuser {
		candidateIDs := make([]string, 0, len(result.Projects))
		for _, project := range result.Projects {
			if project.Assignable {
				candidateIDs = append(candidateIDs, project.ID)
			}
		}
		var err error
		sets, err = access.ProjectPermissionSetsFromDB(tx.WithContext(neutral), actor.ID, candidateIDs)
		if err != nil {
			return result, err
		}
	}
	known := make(map[string]bool, len(result.Projects))
	for index := range result.Projects {
		project := &result.Projects[index]
		known[project.ID] = true
		if project.Assignable && !actor.IsSuperuser {
			project.Assignable = sets[project.ID][access.PermissionApplicationAssign]
		}
		if project.Assignable {
			target := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, DepartmentID: project.DepartmentID, ProjectID: project.ID, AllDepartments: actor.IsSuperuser})
			allowed, err := s.access.HasCasbinPermission(target, &actor, access.PermissionApplicationAssign)
			if err != nil {
				return result, err
			}
			project.Assignable = allowed
		}
	}
	result.Projects = slices.DeleteFunc(result.Projects, func(p Project) bool { return !p.Assignable && !slices.Contains(result.AssignedProjectIDs, p.ID) })
	for _, id := range result.AssignedProjectIDs {
		if !known[id] {
			result.Projects = append(result.Projects, Project{ID: id, Name: "项目不可用"})
		}
	}
	identities := make([][2]string, 0, len(assignments))
	for _, item := range assignments {
		identities = append(identities, [2]string{item.ID, item.TargetProjectID})
	}
	encoded, err := json.Marshal([]any{app.ID, app.ProjectID, app.DepartmentID, app.AssignmentRevision, identities})
	if err != nil {
		return result, err
	}
	digest := sha256.Sum256(encoded)
	result.Revision = hex.EncodeToString(digest[:])
	return result, nil
}
