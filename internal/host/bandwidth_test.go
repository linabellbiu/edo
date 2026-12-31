package host

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func bandwidthExample() BandwidthInput {
	return BandwidthInput{Enabled: true, TotalMbps: 20, ReserveMbps: 10, MarginMbps: 1, Members: []BandwidthMember{
		{HostID: "other-a", MaxMbps: 8}, {HostID: "other-b", MaxMbps: 8},
	}}
}

func TestBandwidthSharedBudget(t *testing.T) {
	p := bandwidthRecord{BandwidthView: BandwidthView{BandwidthInput: bandwidthExample()}}
	t0 := time.Now()
	p.sample(t0, 99)
	if p.PrimaryKbps != nil || !slices.Equal(p.limits(), []int{100, 100}) {
		t.Fatal("首轮不能判为空闲")
	}
	p.sample(t0.Add(5*time.Second), 99+10_000_000)
	if *p.PrimaryKbps != 16000 || !slices.Equal(p.limits(), []int{1500, 1500}) {
		t.Fatalf("繁忙主机错误预算 %v", p.limits())
	}
	p.sample(t0.Add(10*time.Second), 99+10_000_001)
	if *p.PrimaryKbps != 1 || !slices.Equal(p.limits(), []int{4500, 4500}) {
		t.Fatalf("空闲时应保留配置的最低预算 %v", p.limits())
	}
	p.sample(t0.Add(15*time.Second), 0)
	if p.PrimaryKbps != nil {
		t.Fatal("网卡计数回绕不应释放带宽")
	}
	p.sample(t0.Add(60*time.Second), 50)
	if p.PrimaryKbps != nil {
		t.Fatal("长时间未采样不应释放带宽")
	}
	for count := 1; count <= 16; count++ {
		p.Members = make([]BandwidthMember, count)
		for i := range p.Members {
			p.Members[i].MaxMbps = i + 1
		}
		for load := 0; load < 30000; load += 137 {
			p.PrimaryKbps = new(load)
			sum := 0
			for i, r := range p.limits() {
				if r < bandwidthMinKbps || r > p.Members[i].MaxMbps*1000 {
					t.Fatalf("单机上限失效 %d", r)
				}
				sum += r
			}
			if sum > max(count*bandwidthMinKbps, 19000-max(load, 10000)) {
				t.Fatalf("副机合计越界 %d", sum)
			}
		}
	}
}

func TestBandwidthRejectsInvalidInput(t *testing.T) {
	for _, mutate := range []func(*BandwidthInput){
		func(p *BandwidthInput) { p.Members = nil },
		func(p *BandwidthInput) { p.Members[0].HostID = "primary" },
		func(p *BandwidthInput) { p.Members[0].HostID = p.Members[1].HostID },
		func(p *BandwidthInput) { p.Members[1].Interface = "lo" },
		func(p *BandwidthInput) { p.Interface = "eth0; echo" },
		func(p *BandwidthInput) { p.ReserveMbps = 19 },
		func(p *BandwidthInput) { p.MarginMbps = -1 },
		func(p *BandwidthInput) { p.Members[0].MaxMbps = 21 },
		func(p *BandwidthInput) { p.ExcludeCIDRs = []string{"0.0.0.0/0"} },
		func(p *BandwidthInput) { p.ExcludeCIDRs = []string{"::/0"} },
		func(p *BandwidthInput) { p.ExcludeCIDRs = []string{"192.168.2.17/16"} },
	} {
		p := bandwidthExample()
		mutate(&p)
		if err := p.normalize("primary"); !errors.Is(err, ErrBandwidthInput) {
			t.Fatalf("未拦截无效策略 %+v", p)
		}
	}
}

type bandwidthFixture struct {
	s     *Service
	db    *gorm.DB
	actor model.User
	ctx   context.Context
	mu    sync.Mutex
	calls []string
	fail  string
}

func newBandwidthFixture(t *testing.T) *bandwidthFixture {
	t.Helper()
	f := &bandwidthFixture{db: testutil.NewDatabase(t), actor: model.User{ID: uuid.NewString(), IsActive: true, IsSuperuser: true, Username: "bw-admin", DepartmentID: database.DefaultDepartmentID}}
	if err := f.db.Create(&f.actor).Error; err != nil {
		t.Fatal(err)
	}
	f.ctx = database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: f.actor.DepartmentID, UserID: f.actor.ID, AllDepartments: true})
	f.s = NewService(f.db, nil, nil, nil)
	if err := f.db.Model(&model.Host{}).Where("uuid = ?", model.BuiltinLocalHostID).Updates(map[string]any{
		"ssh_host_key_fingerprint": "pin-deployment", "ssh_credential_ciphertext": "fixture",
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"primary", "other-a", "other-b", "spare"} {
		h := model.Host{ID: id, Name: id, DepartmentID: f.actor.DepartmentID, Mode: model.HostModeSSH, SSHHostKeyFingerprint: "pin-" + id, SSHCredentialCiphertext: "fixture", IsActive: true}
		if err := f.db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Create(&model.HostCapability{HostID: id, Kind: model.HostCapabilitySSH}).Error; err != nil {
			t.Fatal(err)
		}
	}
	f.s.bandwidthRun = func(ctx context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		call := op.Action + "/" + h.ID
		f.calls = append(f.calls, call)
		if h.ID == "primary" && op.Action != "sample" {
			t.Errorf("不允许改动受保护主机 %v", op)
		}
		if h.ID != "primary" && op.Owner == "" {
			t.Error("未传入策略身份")
		}
		if f.fail == call {
			return bandwidthResult{}, fmt.Errorf("fixture diagnostic: %w", errBandwidthConflict)
		}
		return bandwidthResult{Interface: "eth0", Bytes: 1250000}, nil
	}
	return f
}

func (f *bandwidthFixture) step(t *testing.T) *BandwidthView {
	t.Helper()
	if err := f.db.Model(&model.HostBandwidthPolicy{}).Where("primary_id = ?", "primary").Update("next_check", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.bandwidthStep(t.Context()); err != nil {
		t.Fatal(err)
	}
	view, err := f.s.Bandwidth(f.ctx, "primary")
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func hasBandwidthCandidate(candidates []BandwidthCandidate, id, primary string) bool {
	return slices.ContainsFunc(candidates, func(h BandwidthCandidate) bool { return h.ID == id && h.PrimaryID == primary })
}

func TestBandwidthLifecycle(t *testing.T) {
	f := newBandwidthFixture(t)
	initial, err := f.s.Bandwidth(f.ctx, "primary")
	if err != nil || initial.State != "disabled" || len(initial.Candidates) != 5 || !hasBandwidthCandidate(initial.Candidates, model.BuiltinLocalHostID, "") || len(f.calls) > 0 {
		t.Fatalf("读取默认设置不能执行 SSH: %+v %v", initial, err)
	}
	input := bandwidthExample()
	input.Members[0].AppliedKbps = 999
	input.ExcludeCIDRs = []string{"2001:db8::/32", "192.0.2.0/24"}
	v, err := f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", input)
	if err != nil || v.State != "pending" || v.Interface != "eth0" || v.Members[0].Interface != "eth0" || v.Members[0].AppliedKbps != 0 || len(f.calls) != 3 {
		t.Fatalf("预检结果 %+v %v %v", v, err, f.calls)
	}
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", input); !errors.Is(err, ErrBandwidthVersion) {
		t.Fatalf("旧版本写入 %v", err)
	}
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, "spare", bandwidthExample()); !errors.Is(err, ErrBandwidthOccupied) {
		t.Fatalf("重复占用 %v", err)
	}
	if err = f.s.SetActive(f.ctx, "other-a", false); !errors.Is(err, ErrBandwidthOccupied) {
		t.Fatalf("停用关联主机 %v", err)
	}
	if err = f.s.Remove(f.ctx, "primary"); !errors.Is(err, ErrBandwidthOccupied) {
		t.Fatalf("删除关联主机 %v", err)
	}
	alias, err := f.s.Bandwidth(f.ctx, "other-b")
	if err != nil || alias.PrimaryID != "primary" || alias.Version != v.Version {
		t.Fatalf("从成员打开 %v %v", alias, err)
	}
	v = f.step(t)
	if v.PrimaryKbps != nil || v.Members[0].AppliedKbps != 100 {
		t.Fatalf("第一次采样 %+v", v)
	}
	// 模拟控制面重启，且下一轮有足够的时间间隔来计算真实速率。
	f.s = &Service{db: f.db, bandwidthRun: f.s.bandwidthRun}
	row, data, err := readBandwidth(f.db, "primary", false)
	if err != nil {
		t.Fatal(err)
	}
	data.SampledAt = new(time.Now().UTC().Add(-5 * time.Second))
	if err = storeBandwidth(f.db, &row, &data); err != nil {
		t.Fatal(err)
	}
	v = f.step(t)
	if v.State != "active" || *v.PrimaryKbps != 0 || v.Members[0].AppliedKbps != 4500 {
		t.Fatalf("重启恢复 %+v", v)
	}
	edited := v.BandwidthInput
	edited.Interface = "eth1"
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", edited); !errors.Is(err, ErrBandwidthTopology) {
		t.Fatalf("更换网卡 %v", err)
	}
	f.fail = "sample/primary"
	v = f.step(t)
	if v.State != "degraded" || v.PrimaryKbps != nil || v.Members[1].AppliedKbps != 100 || strings.Contains(v.Message, "diagnostic") {
		t.Fatalf("采样失败降级 %+v", v)
	}
	stop, err := f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", BandwidthInput{Version: v.Version})
	if err != nil || stop.State != "removing" || stop.Enabled {
		t.Fatalf("停用 %v %v", stop, err)
	}
	f.fail = "remove/other-a"
	v = f.step(t)
	if v.State != "removing" || v.Members[1].State != "disabled" || v.Members[0].State != "degraded" {
		t.Fatalf("清理失败后重试 %+v", v)
	}
	f.calls = nil
	f.fail = ""
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", BandwidthInput{Version: v.Version}); err != nil {
		t.Fatal(err)
	}
	v = f.step(t)
	if v.State != "disabled" || v.Enabled || !slices.Equal(f.calls, []string{"remove/other-a"}) {
		t.Fatalf("仅清理剩余目标 %v %v", v, f.calls)
	}
	if next, err := f.s.bandwidthStep(t.Context()); err != nil || !next.IsZero() {
		t.Fatalf("空队列不应刷新 %v %v", next, err)
	}
	if err = f.s.SetActive(f.ctx, "other-a", false); err != nil {
		t.Fatal(err)
	}
}

func TestBandwidthPreflightIsolationAndRevocation(t *testing.T) {
	f := newBandwidthFixture(t)
	f.fail = "probe/other-b"
	if _, err := f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", bandwidthExample()); !errors.Is(err, ErrBandwidthExisting) {
		t.Fatalf("未识别冲突 %v", err)
	}
	var n int64
	if err := f.db.Model(&model.HostBandwidthBinding{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("预检失败后仍占用主机 %v %v", n, err)
	}
	f.fail = ""
	f.calls = nil
	project := database.GlobalDefaultProjectID()
	exclusion := model.ProjectResourceExclusion{ID: uuid.NewString(), ResourceKind: "host", ResourceID: "other-a", ProjectID: project, IsRemoved: true}
	if err := f.db.Create(&exclusion).Error; err != nil {
		t.Fatal(err)
	}
	scoped := database.WithProjectResourceVisibility(f.ctx, database.ProjectResourceVisibility{ProjectID: project, Kind: "host", Table: "hosts"})
	view, err := f.s.Bandwidth(scoped, "primary")
	if err != nil || len(view.Candidates) != 4 || hasBandwidthCandidate(view.Candidates, "other-a", "") || !hasBandwidthCandidate(view.Candidates, model.BuiltinLocalHostID, "") {
		t.Fatalf("越权候选 %v %v", view, err)
	}
	if _, err = f.s.SaveBandwidth(scoped, f.actor.ID, "primary", bandwidthExample()); !errors.Is(err, ErrBandwidthTarget) || len(f.calls) != 0 {
		t.Fatalf("越权预检 %v", err)
	}
	if err = f.db.Model(&model.Host{}).Where("uuid = ?", "other-a").Update("department_id", uuid.NewString()).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", bandwidthExample()); !errors.Is(err, ErrBandwidthTarget) || len(f.calls) != 0 {
		t.Fatalf("跨部门预检 %v", err)
	}
	if err = f.db.Model(&model.Host{}).Where("uuid = ?", "other-a").Update("department_id", f.actor.DepartmentID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", bandwidthExample()); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err = f.db.Model(&f.actor).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	view = f.step(t)
	if len(f.calls) != 0 || view.State != "degraded" {
		t.Fatalf("撤权后仍执行 %v %+v", f.calls, view)
	}
}
