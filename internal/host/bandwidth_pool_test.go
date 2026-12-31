package host

import (
	"context"
	"errors"
	"fmt"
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
	if _, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{Version: p.Version, Action: "remove", HostIDs: []string{"other-a"}}); err != ErrBandwidthTopology {
		t.Fatal(err)
	}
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
