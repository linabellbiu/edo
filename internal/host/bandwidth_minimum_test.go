package host

import (
	"context"
	"slices"
	"testing"

	"edo/internal/model"
)

func TestBandwidthMinimumValidation(t *testing.T) {
	p := BandwidthInput{Mode: poolDynamic, TotalMbps: 20, Members: []BandwidthMember{
		{Priority: true}, {MinKbps: 19500}, {MinKbps: 500, MaxMbps: 3},
	}}
	if err := p.checkPoolQuota(); err != nil {
		t.Fatal("上限跟随带宽且最低值合计等于总带宽应可保存", err)
	}
	p.Members[2].MinKbps = 99
	if err := p.checkPoolQuota(); err != ErrBandwidthMinimum {
		t.Fatal("应阻止低于执行器最小值的设置", err)
	}
}

func TestBandwidthMinimumBlocksOvercommittedAddition(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "primary", "other-a")
	p.Mode, p.Members[0].Priority, p.Members[1].MinKbps = poolDynamic, true, 19901
	p, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p)
	if err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	_, err = f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{
		Action: "add", Version: p.Version, HostIDs: []string{"other-b"},
	})
	if err != ErrBandwidthMinimumTotal || len(f.calls) != 0 {
		t.Fatal("新增主机的默认最低带宽超出余量时不得操作主机", err, f.calls)
	}
	if err = protectBandwidthHost(f.db, "other-b"); err != nil {
		t.Fatal("超额添加后不应占用新主机", err)
	}
}

func TestBandwidthDynamicMinimumAtCeiling(t *testing.T) {
	p := bandwidthRecord{}
	p.Mode, p.TotalMbps, p.PrimaryKbps = poolDynamic, 20, new(0)
	p.Members = []BandwidthMember{{MinKbps: 3000, MaxMbps: 3}, {MinKbps: 5000, MaxMbps: 5}}
	if got := p.limits(); !slices.Equal(got, []int{3000, 5000}) {
		t.Fatal("所有主机上下限相同时不再分摊余量", got)
	}
	p.Members[0].MinKbps, p.PrimaryKbps = 0, nil
	if got := p.limits(); !slices.Equal(got, []int{100, 5000}) {
		t.Fatal("未指定最低值的主机应沿用 100 Kbps", got)
	}
}

func TestBandwidthPoolDynamicMinimumLifecycle(t *testing.T) {
	f := newBandwidthFixture(t)
	p := f.pool(t, "primary", "other-a", "other-b", "spare")
	p.Mode, p.Members[0].Priority = poolDynamic, true
	p.Members[1].MinKbps, p.Members[1].MaxMbps = 1000, 3
	p.Members[2].MinKbps, p.Members[2].MaxMbps = 500, 5
	p.Members[3].MinKbps, p.Members[3].MaxMbps = 500, 3
	var sent uint64
	run := f.s.bandwidthRun
	f.s.bandwidthRun = func(ctx context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
		result, err := run(ctx, h, op)
		if op.Action == "sample" {
			result.Bytes = sent
		}
		return result, err
	}
	step := func(bytes uint64) {
		t.Helper()
		sent += bytes
		if p.SampledAt != nil {
			if err := f.db.Exec("UPDATE host_bandwidth_policies SET data=jsonb_set(data,'{sampled_at}',to_jsonb(now()-interval '5 seconds')) WHERE uuid=?", p.ID).Error; err != nil {
				t.Fatal(err)
			}
		}
		p = f.poolStep(t, p.ID)
	}
	check := func(state string, want ...int) {
		t.Helper()
		var got []int
		for _, m := range p.Members[1:] {
			got = append(got, m.AppliedKbps)
		}
		if p.State != state || !slices.Equal(got, want) {
			t.Fatalf("期望 %s %v Kbps，实际 %s %v Kbps", state, want, p.State, got)
		}
	}
	if _, err := f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	step(0)
	check("pending", 1000, 500, 500)
	step(25_000_000)
	check("active", 1000, 500, 500)
	step(0)
	check("active", 3000, 5000, 3000)
	f.fail = "sample/primary"
	step(0)
	check("degraded", 1000, 500, 500)
	f.fail = ""
	step(0)
	check("pending", 1000, 500, 500)
	step(0)
	check("active", 3000, 5000, 3000)

	p, err := f.s.ChangeBandwidthMembers(f.ctx, f.actor.ID, p.ID, BandwidthMembership{
		Action: "remove", Version: p.Version, HostIDs: []string{"other-b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 重建服务后从数据库读取保留份额。按本轮实际采样值核对，避免依赖调度耗时。
	f.s = &Service{db: f.db, bandwidthRun: f.s.bandwidthRun}
	step(8_437_500)
	load := p.Members[0].SampledKbps
	if !p.HasUnassignedShare || load == nil || *load <= 9000 || *load >= 18000 {
		t.Fatal("应在部分负载下保留已移除主机的份额", p)
	}
	// 原三个最低值共 2000 Kbps，剩余空间的权重分别为 2000、4500、2500。
	spare := 18000 - *load
	check("active", 1000+spare*2/9, 500+spare*5/18)
	p.Members[1].MinKbps = 1500
	if _, err = f.s.SaveBandwidthPool(f.ctx, f.actor.ID, p.ID, *p); err != nil {
		t.Fatal(err)
	}
	step(25_000_000)
	check("active", 1500, 500)
	if p.HasUnassignedShare || p.Members[1].MinKbps != 1500 {
		t.Fatal("修改最低值后应按当前成员重新计算", p)
	}
}
