package database

import (
	"reflect"
	"testing"
	"time"

	"edo/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestEffectiveProjectMembersPreservesStoredRowsAndVirtualTime(t *testing.T) {
	verifyEffectiveProjectMembers(t, openGlobalDefaultProjectDatabase(t))
}

func verifyEffectiveProjectMembers(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Transaction(LockDefaultProjectMembership); err != nil {
		t.Fatal(err)
	}
	users := []model.User{
		{ID: uuid.NewString(), Username: "effective_virtual", DepartmentID: DefaultDepartmentID, IsActive: true},
		{ID: uuid.NewString(), Username: "effective_legacy", DepartmentID: DefaultDepartmentID, IsActive: true},
		{ID: uuid.NewString(), Username: "effective_ordinary", DepartmentID: DefaultDepartmentID, IsActive: true},
	}
	if err := db.Create(&users).Error; err != nil {
		t.Fatal(err)
	}
	p := model.Project{ID: uuid.NewString(), Name: "合成停用普通项目", DepartmentID: DefaultDepartmentID, IsActive: false}
	if err := db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	joined := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	rows := []model.ProjectMember{
		{ProjectID: GlobalDefaultProjectID(), UserID: users[1].ID, CreatedAt: joined},
		{ProjectID: GlobalDefaultProjectID(), UserID: users[2].ID, CreatedAt: joined},
		{ProjectID: p.ID, UserID: users[2].ID, CreatedAt: joined},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	var before []model.ProjectMember
	if err := db.Order("id").Find(&before).Error; err != nil {
		t.Fatal(err)
	}
	var got []model.ProjectMember
	if err := EffectiveProjectMembers(db).Where("user_id IN ?", []string{users[0].ID, users[1].ID, users[2].ID}).Order("user_id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("有效成员数量错误: %+v", got)
	}
	byUser := map[string]model.ProjectMember{}
	for _, row := range got {
		byUser[row.UserID] = row
	}
	if row := byUser[users[0].ID]; row.RowID != 0 || !row.CreatedAt.IsZero() || row.ProjectID != GlobalDefaultProjectID() {
		t.Fatalf("虚拟成员伪造身份/时间: %+v", row)
	}
	if row := byUser[users[1].ID]; row.RowID != rows[0].RowID || !row.CreatedAt.Equal(joined) {
		t.Fatalf("历史成员身份改变: %+v", row)
	}
	if row := byUser[users[2].ID]; row.ProjectID != p.ID || row.RowID != rows[2].RowID {
		t.Fatalf("停用普通项目恢复默认资格: %+v", row)
	}
	var after []model.ProjectMember
	if err := db.Order("id").Find(&after).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("读取有效集合改写了持久成员行")
	}
}
