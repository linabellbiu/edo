package host

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
)

func (f *bandwidthFixture) pool(t *testing.T, ids ...string) *BandwidthPool {
	t.Helper()
	p, err := f.s.CreateBandwidthPool(f.ctx, f.actor.ID, "共享线路", 20)
	if err != nil || len(p.Members) != 0 || p.Mode != poolNone || p.ID == "" {
		t.Fatal(p, err)
	}
	if len(ids) > 0 {
		p, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Version: p.Version, Action: "add", HostIDs: ids})
		if err != nil || len(p.Members) != len(ids) || p.State != "disabled" || len(f.calls) != 0 {
			t.Fatal(err, p)
		}
	}
	return p
}

func (f *bandwidthFixture) poolStep(t *testing.T, id string) *BandwidthPool {
	t.Helper()
	if err := f.db.Model(&model.HostBandwidthPolicy{}).Where("uuid = ?", id).Update("next_check", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.bandwidthStep(t.Context()); err != nil {
		t.Fatal(err)
	}
	pools, err := f.s.BandwidthPools(f.ctx, f.actor.ID)
	if err != nil || len(pools) != 1 || pools[0].ID != id {
		t.Fatal(pools, err)
	}
	return &pools[0]
}

func TestBandwidthPoolBatchAcrossProjects(t *testing.T) {
	f := newBandwidthFixture(t)
	var ids []string
	var hosts []model.Host
	var caps []model.HostCapability
	for i := range 100 {
		id := fmt.Sprintf("test-%03d", i)
		ids = append(ids, id)
		hosts = append(hosts, model.Host{ID: id, Name: id, DepartmentID: f.actor.DepartmentID, Mode: model.HostModeSSH, SSHHostKeyFingerprint: "pin-" + id, SSHCredentialCiphertext: "fixture", IsActive: true})
		caps = append(caps, model.HostCapability{HostID: id, Kind: model.HostCapabilitySSH})
	}
	if err := f.db.Create(&hosts).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&caps).Error; err != nil {
		t.Fatal(err)
	}
	p := f.pool(t, ids...)
	if _, err := f.s.CreateBandwidthPool(f.ctx, f.actor.ID, " 共享线路 ", 20); err != ErrBandwidthName {
		t.Fatal("名称重复", err)
	}
	if _, err := f.s.bandwidthStep(f.ctx); err != nil || len(f.calls) > 0 {
		t.Fatal("只关联时不执行操作", err)
	}
	if err := f.s.DeleteBandwidthPool(f.ctx, f.actor.ID, p.ID, p.Version); err != ErrBandwidthNotEmpty {
		t.Fatal(err)
	}
	other, err := f.s.CreateBandwidthPool(f.ctx, f.actor.ID, "备用", 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, other.ID, BandwidthMembership{Action: "add", Version: other.Version, HostIDs: []string{"spare", ids[0]}}); err != ErrBandwidthOccupied {
		t.Fatal(err)
	}
	if err = protectBandwidthHost(f.db, "spare"); err != nil {
		t.Fatal("部分绑定未回滚", err)
	}
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, ids[0], fixedLimit(3)); err != ErrBandwidthOccupied {
		t.Fatal(err)
	}
	if _, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Action: "remove", Version: "stale", HostIDs: ids}); err != ErrBandwidthVersion {
		t.Fatal(err)
	}
	project := database.GlobalDefaultProjectID()
	scope := database.WithProjectResourceVisibility(f.ctx, database.ProjectResourceVisibility{ProjectID: project, Kind: "host", Table: "hosts"})
	if err = f.db.Create(&model.ProjectResourceExclusion{ID: "excluded", ResourceKind: "host", ResourceID: ids[12], ProjectID: project, IsRemoved: true}).Error; err != nil {
		t.Fatal(err)
	}
	visible, err := f.s.BandwidthPools(scope, f.actor.ID)
	if err != nil || len(visible) != 2 || len(visible[0].Members)+len(visible[1].Members) != len(ids) {
		t.Fatal("带宽不应按当前项目隐藏成员", err, len(visible))
	}
	var count int64
	if err = f.db.WithContext(scope).Model(&model.Host{}).Where("uuid = ?", ids[12]).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("普通主机查询仍需保留原项目范围", err, count)
	}
	p, err = f.s.ChangeBandwidthMembers(scope, f.actor.ID, p.ID, BandwidthMembership{Action: "remove", Version: p.Version, HostIDs: ids})
	if err != nil || len(p.Members) != 0 {
		t.Fatal(err)
	}
	if err = f.s.DeleteBandwidthPool(f.ctx, f.actor.ID, p.ID, p.Version); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) > 0 {
		t.Fatal(f.calls)
	}
}

func TestBandwidthPoolManualOnlySelectedHosts(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, model.BuiltinLocalHostID, "other-a", "other-b")
	p.Mode = poolManual
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != ErrBandwidthQuota {
		t.Fatal(err)
	}
	p.Members[1].MaxMbps = 6
	p.Members[1].AppliedKbps = 90000
	p, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p)
	if err != nil || p.Members[1].AppliedKbps != 0 || !slices.Equal(f.calls, []string{"probe/other-a"}) {
		t.Fatal(p, err, f.calls)
	}
	p = f.poolStep(t, p.ID)
	if p.Members[1].AppliedKbps != 6000 || p.State != "active" || len(f.calls) != 2 {
		t.Fatal(p, f.calls)
	}
	p.Members[1].Interface = "eth1"
	if _, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != ErrBandwidthTopology {
		t.Fatal("运行期间仍不可替换既有限速网卡", err)
	}
	p.Members[1].Interface = "eth0"
	p.Members[1].MaxMbps, p.Members[2].MaxMbps = 0, 4
	p, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p)
	if err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	if !slices.Contains(f.calls, "remove/other-a") || p.Members[2].AppliedKbps != 4000 || p.Members[1].AppliedKbps != 0 {
		t.Fatal(p, f.calls)
	}
	p.Mode = poolNone
	p.Members = nil
	if _, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	f.fail = "remove/other-b"
	p = f.poolStep(t, p.ID)
	if p.State != "removing" || p.Members[2].AppliedKbps != 4000 {
		t.Fatal(p)
	}
	f.fail = ""
	p = f.poolStep(t, p.ID)
	if p.Mode != poolNone || len(p.Members) != 3 || p.State != "disabled" || p.Members[2].AppliedKbps != 0 {
		t.Fatal(p)
	}
	for _, call := range f.calls {
		if call == "apply/"+model.BuiltinLocalHostID || call == "remove/"+model.BuiltinLocalHostID {
			t.Fatal("误改未限速主机")
		}
	}
	if err = protectBandwidthHost(f.db, "other-b"); !errors.Is(err, ErrBandwidthOccupied) {
		t.Fatal("停用不应丢失关联")
	}
}

func TestBandwidthPoolManualIndependentCaps(t *testing.T) {
	f := newBandwidthFixture(t)
	const a, b, c, d = "primary", "other-a", "other-b", "spare"
	p := f.pool(t, a, b, c)
	applied := map[string]string{}
	f.s.bandwidthRun = func(_ context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		args, err := op.arguments()
		if err != nil {
			return bandwidthResult{}, err
		}
		f.calls = append(f.calls, op.Action+"/"+h.ID)
		switch op.Action {
		case "probe":
		case "apply":
			applied[h.ID] = args[3]
		default:
			t.Errorf("手动限速不应执行 %s", op.Action)
		}
		return bandwidthResult{Interface: "eth0", Identity: h.ID}, nil
	}
	p.Mode = poolManual
	p.Members[0].MaxMbps, p.Members[1].MaxMbps, p.Members[2].MaxMbps = 20, 3, 5
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	want := map[string]string{a: "20000", b: "3000", c: "5000"}
	if p.TotalMbps != 20 || p.State != "active" || !maps.Equal(applied, want) {
		t.Fatal("不能按总带宽折算各台上限", p, applied)
	}
	f.calls = nil
	p, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Action: "add", Version: p.Version, HostIDs: []string{d}})
	if err != nil {
		t.Fatal(err)
	}
	p.Members[3].MaxMbps = 3
	if _, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	want[d] = "3000"
	if p.State != "active" || !maps.Equal(applied, want) || !slices.Equal(f.calls, []string{"probe/" + d, "apply/" + d}) {
		t.Fatal("只应新增 D 的限速", p, applied, f.calls)
	}
	for _, m := range p.Members {
		if m.State != "active" || m.AppliedKbps != m.MaxMbps*1000 || fmt.Sprint(m.AppliedKbps) != want[m.HostID] {
			t.Fatal("保存上限与实际下发不符", m)
		}
	}
}

func TestBandwidthManualFailureDoesNotBlockOtherHosts(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "other-a", "other-b")
	p.Mode, p.Members[0].MaxMbps, p.Members[1].MaxMbps = poolManual, 20, 3
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	p.Members[0].MaxMbps, p.Members[1].MaxMbps = 5, 20
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	f.fail = "apply/other-a"
	p = f.poolStep(t, p.ID)
	if p.State != "degraded" || p.Members[0].State != "degraded" || p.Members[0].AppliedKbps != 20000 ||
		p.Members[1].State != "active" || p.Members[1].AppliedKbps != 20000 {
		t.Fatal("A 降速失败时 B 仍应独立提高上限", p)
	}
	f.fail, f.calls = "", nil
	p = f.poolStep(t, p.ID)
	if p.State != "active" || p.Members[0].AppliedKbps != 5000 || !slices.Equal(f.calls, []string{"apply/other-a"}) {
		t.Fatal("只应重试 A", p, f.calls)
	}
}

func TestBandwidthManualRetryAfterVerification(t *testing.T) {
	f := newBandwidthFixture(t)
	hosts := map[string]model.Host{"other-a": {ID: "other-a"}, "other-b": {ID: "other-b"}}
	p := bandwidthRecord{}
	p.Mode, p.Enabled = poolManual, true
	p.Members = []BandwidthMember{{HostID: "other-a", MaxMbps: 20}, {HostID: "other-b", MaxMbps: 3}}
	f.fail = "apply/other-a"
	f.s.adjustPool(f.ctx, hosts, bandwidthTestOwner, &p)
	if p.State != "degraded" || p.Members[1].AppliedKbps != 3000 {
		t.Fatal("首次下发须保留成功主机状态", p)
	}
	f.fail, f.calls = "", nil
	f.s.adjustPool(f.ctx, hosts, bandwidthTestOwner, &p)
	if p.State != "active" || !slices.Equal(f.calls, []string{"apply/other-a"}) {
		t.Fatal("复核周期内不应重复下发成功主机", p, f.calls)
	}
}

func TestBandwidthDynamicFailedDecreaseStillBlocksIncrease(t *testing.T) {
	f := newBandwidthFixture(t)
	hosts := map[string]model.Host{"other-a": {ID: "other-a"}, "other-b": {ID: "other-b"}}
	p := bandwidthRecord{}
	p.Mode, p.Enabled = poolDynamic, true
	p.Members = []BandwidthMember{{HostID: "other-a", AppliedKbps: 15000}, {HostID: "other-b", AppliedKbps: 5000}}
	f.fail = "apply/other-a"
	f.s.applyBandwidthMembers(f.ctx, hosts, bandwidthTestOwner, &p, []int{5000, 15000})
	if p.State != "degraded" || p.Members[1].AppliedKbps != 5000 || !slices.Equal(f.calls, []string{"apply/other-a"}) {
		t.Fatal("共享余量时必须先确认降速再提速", p, f.calls)
	}
}

func TestBandwidthPoolAddToActiveManual(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "other-a")
	p.Mode, p.Members[0].MaxMbps = poolManual, 5
	p.ExcludeCIDRs = []string{"10.0.0.0/8"}
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	f.calls = nil
	add := BandwidthMembership{Action: "add", Version: p.Version, HostIDs: []string{"other-b"}}
	next, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, add)
	if err != nil || next.Version == p.Version || next.State != "active" || len(next.Members) != 2 ||
		next.Members[0] != p.Members[0] || next.Members[0].AppliedKbps != 5000 || !slices.Equal(next.ExcludeCIDRs, p.ExcludeCIDRs) ||
		next.Members[1].BandwidthMember != (BandwidthMember{HostID: "other-b", State: "disabled"}) || len(f.calls) != 0 {
		t.Fatal("手动追加应保留原限速，新主机默认不限速", next, err, f.calls)
	}
	if _, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, add); err != ErrBandwidthVersion {
		t.Fatal("重复提交应按版本拒绝", err)
	}
	next.Members[1].MaxMbps = 3
	if _, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *next); err != nil || !slices.Equal(f.calls, []string{"probe/other-b"}) {
		t.Fatal("首次设置上限应仅核验新主机", err, f.calls)
	}
	p = f.poolStep(t, p.ID)
	if p.Members[0].AppliedKbps != 5000 || p.Members[1].AppliedKbps != 3000 || p.Members[1].Interface != "eth0" ||
		!slices.Equal(f.calls, []string{"probe/other-b", "apply/other-b"}) {
		t.Fatal(p, f.calls)
	}
	p.Mode = poolNone
	p, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Action: "add", Version: p.Version, HostIDs: []string{"spare"}}); err != ErrBandwidthRemoving {
		t.Fatal("撤销期间不能改变主机范围", err)
	}
}

func TestBandwidthPoolAddToActiveDynamic(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "primary", "other-a")
	p.Mode, p.Members[0].Priority = poolDynamic, true
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	advanceSample := func() {
		t.Helper()
		if err := f.db.Exec("UPDATE host_bandwidth_policies SET data=jsonb_set(data,'{sampled_at}',to_jsonb(now()-interval '5 seconds')) WHERE uuid=?", p.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	advanceSample()
	p = f.poolStep(t, p.ID)
	before, _, err := readBandwidth(f.db, p.ID, false)
	if err != nil || p.State != "active" || p.Members[1].AppliedKbps != 20000 {
		t.Fatal(p, err)
	}
	add := BandwidthMembership{Action: "add", Version: p.Version, HostIDs: []string{"other-b", "spare"}}
	f.fail = "probe/spare"
	if _, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, add); err != ErrBandwidthExisting || protectBandwidthHost(f.db, "other-b") != nil {
		t.Fatal("任一新主机存在冲突时必须回滚整批", err)
	}
	f.calls, f.fail, add.HostIDs = nil, "", []string{"other-b"}
	next, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, add)
	if err != nil || !slices.Equal(f.calls, []string{"probe/other-b"}) || len(next.Members) != 3 || !next.Members[0].Priority ||
		next.Members[1] != p.Members[1] || next.Members[2].BandwidthMember != (BandwidthMember{HostID: "other-b", State: "pending", Interface: "eth0"}) {
		t.Fatal("只探测新加入的普通主机", next, err, f.calls)
	}
	after, _, err := readBandwidth(f.db, p.ID, false)
	if err != nil || !before.NextCheck.Equal(*after.NextCheck) || !p.SampledAt.Equal(*next.SampledAt) {
		t.Fatal("保留动态调度与采样时间", err)
	}
	advanceSample()
	p = f.poolStep(t, p.ID)
	if p.State != "active" || p.Members[1].AppliedKbps != 10000 || p.Members[2].AppliedKbps != 10000 {
		t.Fatal("下一次调度应保留优先主机采样并重新分配余量", p)
	}
	f.calls = nil
	remove := BandwidthMembership{Action: "remove", Version: p.Version, HostIDs: []string{"primary", "other-b"}}
	if _, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, remove); err != ErrBandwidthLastPriority || len(f.calls) != 0 {
		t.Fatal("还有普通主机时必须保留优先主机", err, f.calls)
	}
	remove.HostIDs = []string{"other-b"}
	p, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, remove)
	if err != nil || !slices.Equal(f.calls, []string{"remove/other-b"}) || p.Mode != poolDynamic || p.State != "active" || !p.HasUnassignedShare {
		t.Fatal("不能影响其他成员的限速", p, err, f.calls)
	}
	f.calls = nil
	advanceSample()
	p = f.poolStep(t, p.ID)
	if p.State != "active" || p.Members[1].AppliedKbps != 10000 || !slices.Equal(f.calls, []string{"sample/primary"}) {
		t.Fatal("移除后仅采样，不能把空出的份额分给其余主机", p, f.calls)
	}
	remove.HostIDs, remove.Version = []string{"other-a"}, p.Version
	p, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, remove)
	if err != nil || p.Mode != poolNone || p.State != "disabled" || len(p.Members) != 1 || p.Members[0].Priority || p.SampledAt != nil || p.HasUnassignedShare {
		t.Fatal("移除最后一台参与分配的主机后应恢复不限速", p, err)
	}
}

func TestBandwidthPoolRemovalKeepsSharesAcrossSamples(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "primary", "other-a", "other-b", "spare")
	p.Mode, p.Members[0].Priority = poolDynamic, true
	p.Members[2].MaxMbps, p.Members[3].MaxMbps = 8, 4
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	f.poolStep(t, p.ID)
	step := func() *BandwidthPool {
		t.Helper()
		if err := f.db.Exec("UPDATE host_bandwidth_policies SET data=jsonb_set(data,'{sampled_at}',to_jsonb(now()-interval '5 seconds')) WHERE uuid=?", p.ID).Error; err != nil {
			t.Fatal(err)
		}
		return f.poolStep(t, p.ID)
	}
	p = step()
	original := p.Members[1].AppliedKbps
	if original <= 100 || original >= 20000 {
		t.Fatal("初始带宽应按不同上限分配", p)
	}
	f.calls = nil
	p, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{
		Action: "remove", Version: p.Version, HostIDs: []string{"other-b", "spare"},
	})
	if err != nil || len(p.Members) != 2 || !p.HasUnassignedShare || p.Members[1].AppliedKbps != original {
		t.Fatal(p, err)
	}
	p.Name = "共享线路改名"
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	f.s = &Service{db: f.db, bandwidthRun: f.s.bandwidthRun}
	for range 2 {
		p = step()
		if p.Name != "共享线路改名" || p.Members[1].MaxMbps != 0 || p.Members[1].AppliedKbps != original || slices.Contains(f.calls, "apply/other-a") {
			t.Fatal("批量移除、改名及服务重启不能引起提速", p, f.calls)
		}
	}
	p.Members[1].MaxMbps = 18
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	if p = step(); p.HasUnassignedShare || p.Members[1].AppliedKbps != 18000 {
		t.Fatal("明确修改配额后按当前成员计算", p)
	}
}

func TestBandwidthPoolRemovalKeepsDynamicRatio(t *testing.T) {
	p := bandwidthRecord{}
	p.TotalMbps, p.PrimaryKbps = 20, new(8000)
	p.Members = []BandwidthMember{{MaxMbps: 20}}
	p.retainShare(BandwidthMember{State: "active", AppliedKbps: 6000})
	if got := p.limits()[0]; got != 6000 {
		t.Fatalf("移除普通主机后应保持原来的 6 Mbps，实际 %d Kbps", got)
	}
	p.retainShare(BandwidthMember{Priority: true, SampledKbps: new(3000)})
	p.PrimaryKbps = new(5000)
	if got := p.limits()[0]; got != 6000 {
		t.Fatalf("移除优先主机后不能释放其份额，实际 %d Kbps", got)
	}
	p.PrimaryKbps = new(7000)
	if got := p.limits()[0]; got != 5000 {
		t.Fatalf("在组优先主机流量变化时应按原比例调节，实际 %d Kbps", got)
	}
}

func TestBandwidthPoolRemoveBeforeFirstAllocation(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "primary", "other-a")
	p.Mode, p.Members[0].Priority = poolDynamic, true
	p, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p)
	if err != nil {
		t.Fatal(err)
	}
	p, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Action: "add", Version: p.Version, HostIDs: []string{"other-b"}})
	if err != nil {
		t.Fatal(err)
	}
	p, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Action: "remove", Version: p.Version, HostIDs: []string{"other-b"}})
	if err != nil || p.HasUnassignedShare {
		t.Fatal("没有参与过分配的主机不能占用带宽", p, err)
	}
}

func TestBandwidthPoolRemoveFromActiveManual(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "other-a", "other-b", "spare")
	p.Mode, p.Members[0].MaxMbps, p.Members[1].MaxMbps = poolManual, 5, 8
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	f.calls, f.fail = nil, "remove/other-b"
	remove := BandwidthMembership{Action: "remove", Version: p.Version, HostIDs: []string{"other-a", "other-b"}}
	if _, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, remove); err != ErrBandwidthExisting ||
		!slices.Contains(f.calls, "remove/other-a") || !slices.Contains(f.calls, "apply/other-a") || !errors.Is(protectBandwidthHost(f.db, "other-a"), ErrBandwidthOccupied) {
		t.Fatal("部分撤销失败时要保留原关联并恢复上限", err, f.calls)
	}
	f.calls, f.fail, remove.HostIDs = nil, "", []string{"other-a"}
	next, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, remove)
	if err != nil || next.State != "active" || len(next.Members) != 2 || next.Members[0] != p.Members[1] ||
		!slices.Equal(f.calls, []string{"remove/other-a"}) || protectBandwidthHost(f.db, "other-a") != nil {
		t.Fatal("仅撤销所选主机的规则和关联", next, err, f.calls)
	}
	f.calls, remove.HostIDs, remove.Version = nil, []string{"other-b"}, next.Version
	next, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, remove)
	if err != nil || next.Mode != poolNone || len(next.Members) != 1 || next.Members[0].HostID != "spare" || !slices.Equal(f.calls, []string{"remove/other-b"}) {
		t.Fatal("最后一台手动限速主机移除后应保留未限速的主机", next, err, f.calls)
	}
}

func TestBandwidthPoolRestoreFailure(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "other-a", "other-b", "spare")
	p.Mode, p.Members[0].MaxMbps, p.Members[1].MaxMbps, p.Members[2].MaxMbps = poolManual, 5, 8, 3
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	original := f.s.bandwidthRun
	f.s.bandwidthRun = func(ctx context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
		if (op.Action == "remove" && h.ID == "other-b") || (op.Action == "apply" && h.ID == "other-a") {
			return bandwidthResult{}, ErrBandwidthExecutor
		}
		return original(ctx, h, op)
	}
	remove := BandwidthMembership{Action: "remove", Version: p.Version, HostIDs: []string{"other-a", "other-b"}}
	if _, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, remove); err == nil {
		t.Fatal("部分主机撤销失败时不能确认移除")
	}
	row, after, err := readBandwidth(f.db, p.ID, false)
	if err != nil || after.Version != p.Version || after.State != "degraded" || len(after.Members) != 3 ||
		after.Members[0].State != "degraded" || after.Members[1].State != "active" || after.Members[2].State != "active" ||
		row.NextCheck == nil || row.NextCheck.After(time.Now()) {
		t.Fatal("应保留全部关联并标出未恢复的主机，立即安排重试", err, after, row.NextCheck)
	}
	f.s.bandwidthRun, f.calls = original, nil
	p = f.poolStep(t, p.ID)
	if p.State != "active" || p.Members[0].AppliedKbps != 5000 || !slices.Equal(f.calls, []string{"apply/other-a"}) {
		t.Fatal("应只重试未恢复的主机", p, f.calls)
	}
}

func TestBandwidthPoolDynamicMinimumBudget(t *testing.T) {
	p := BandwidthInput{Mode: poolDynamic, TotalMbps: 1, Members: make([]BandwidthMember, 11)}
	p.Members[0].Priority = true
	if err := p.checkPoolQuota(); err != nil {
		t.Fatal(err)
	}
	p.Members = append(p.Members, BandwidthMember{})
	if err := p.checkPoolQuota(); err != ErrBandwidthMinimumTotal {
		t.Fatal("追加后不能突破普通主机最低配额", err)
	}
}

func TestBandwidthPoolRevokedPermission(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "other-a")
	p.Mode, p.Members[0].MaxMbps = poolManual, 6
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err := f.db.Model(&f.actor).Update("is_superuser", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.BandwidthPools(f.ctx, f.actor.ID); !errors.Is(err, ErrBandwidthPermission) {
		t.Fatal("撤权后仍可查看带宽", err)
	}
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); !errors.Is(err, ErrBandwidthPermission) {
		t.Fatal("撤权后仍可配置带宽", err)
	}
	if _, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Action: "add", Version: p.Version, HostIDs: []string{"spare"}}); !errors.Is(err, ErrBandwidthPermission) {
		t.Fatal("撤权后仍可添加主机", err)
	}
	if _, err := f.s.BandwidthNetwork(f.ctx, f.actor.ID, "other-a", ""); !errors.Is(err, ErrBandwidthPermission) {
		t.Fatal("撤权后仍可读取网卡", err)
	}
	if _, err := f.s.bandwidthStep(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, data, err := readBandwidth(f.db, p.ID, false)
	if err != nil || len(f.calls) != 0 || data.State != "degraded" {
		t.Fatal("撤权后必须暂停下发", err, f.calls, data.State)
	}
}

func TestBandwidthPoolMultiplePriorities(t *testing.T) {
	f := newBandwidthFixture(t)
	if err := f.db.Model(&model.Host{}).Where("uuid IN ?", []string{"primary", "other-b"}).Update("department_id", "second").Error; err != nil {
		t.Fatal(err)
	}
	p := f.pool(t, "primary", model.BuiltinLocalHostID, "other-a", "other-b")
	p.Mode = poolDynamic
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != ErrBandwidthPriority {
		t.Fatal(err)
	}
	p.Members[0].Priority, p.Members[1].Priority = true, true
	calls := map[string]int{}
	var remaining uint64
	offline := false
	f.s.bandwidthRun = func(_ context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		calls[op.Action+"/"+h.ID]++
		if (h.ID == "primary" || h.ID == model.BuiltinLocalHostID) && op.Action != "sample" {
			t.Errorf("不得修改优先主机圈定的出口 %s", op.Action)
		}
		if h.ID == model.BuiltinLocalHostID && offline {
			return bandwidthResult{}, ErrBandwidthExecutor
		}
		return bandwidthResult{Interface: "eth0", Bytes: remaining, Identity: h.ID}, nil
	}
	p, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p)
	if err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	if p.State != "pending" || p.Members[2].AppliedKbps != 100 {
		t.Fatal(p)
	}
	// 两台各发送约 4 Mbps，剩余约 12 Mbps 由两台等分。
	if err = f.db.Exec("UPDATE host_bandwidth_policies SET data=jsonb_set(data,'{sampled_at}',to_jsonb(now()-interval '5 seconds')) WHERE uuid=?", p.ID).Error; err != nil {
		t.Fatal(err)
	}
	remaining = 2500000
	p = f.poolStep(t, p.ID)
	if got := p.Members[2].AppliedKbps; got < 5800 || got > 6500 || p.Members[3].AppliedKbps != got || p.State != "active" {
		t.Fatal(p)
	}
	if p.SampledAt == nil || p.Members[0].SampledKbps == nil || *p.Members[0].SampledKbps < 3700 || p.Members[1].SampledKbps == nil || p.Members[2].SampledKbps != nil {
		t.Fatal("优先主机实测速率缺失", p)
	}
	offline = true
	p = f.poolStep(t, p.ID)
	if p.State != "degraded" || p.Members[2].AppliedKbps != 100 || p.Members[3].AppliedKbps != 100 {
		t.Fatal(p)
	}
	// 连接恢复后重新采样，再验证移除其中一台不会重置其余主机的计数。
	offline = false
	p = f.poolStep(t, p.ID)
	if p.State != "pending" || p.SampledAt == nil {
		t.Fatal("恢复后应重新建立采样基线", p)
	}
	p, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Action: "remove", Version: p.Version, HostIDs: []string{"primary"}})
	if err != nil || len(p.Members) != 3 || !p.Members[0].Priority {
		t.Fatal("有其他优先主机时可移除优先主机", p, err)
	}
	if err = f.db.Exec("UPDATE host_bandwidth_policies SET data=jsonb_set(data,'{sampled_at}',to_jsonb(now()-interval '5 seconds')) WHERE uuid=?", p.ID).Error; err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	if p.State != "active" || p.Members[1].AppliedKbps != 10000 || p.Members[2].AppliedKbps != 10000 {
		t.Fatal("优先主机移除后不能把原总数当成其余主机的采样基数", p)
	}
	offline = true
	p = f.poolStep(t, p.ID)
	if p.State != "degraded" || len(p.Members) != 3 || p.Members[1].AppliedKbps != 100 || p.Members[2].AppliedKbps != 100 {
		t.Fatal(p)
	}
	p.Mode = poolNone
	if _, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	p = f.poolStep(t, p.ID)
	if p.State != "disabled" || calls["remove/other-a"] != 1 || calls["remove/other-b"] != 1 {
		t.Fatal(p, calls)
	}
}

func TestBandwidthPoolExistingPolicyStop(t *testing.T) {
	f := newBandwidthFixture(t)
	if _, err := f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", bandwidthExample()); err != nil {
		t.Fatal(err)
	}
	pools, err := f.s.BandwidthPools(f.ctx, f.actor.ID)
	if err != nil || len(pools) != 1 || !pools[0].Legacy || len(pools[0].Members) != 3 || !pools[0].Members[0].Priority {
		t.Fatal(err, pools)
	}
	old := pools[0]
	old.Mode = poolNone
	if _, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, old.ID, old); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.bandwidthStep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pools, err = f.s.BandwidthPools(f.ctx, f.actor.ID); err != nil || len(pools) != 0 || !slices.Contains(f.calls, "remove/other-b") {
		t.Fatal(err, pools)
	}
}
