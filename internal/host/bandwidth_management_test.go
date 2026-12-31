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

func fixedLimit(mbps int) BandwidthInput {
	return BandwidthInput{Mode: bandwidthFixed, Enabled: true, TotalMbps: mbps}
}

func TestBandwidthNetworkPreviewAndExecutorIdentity(t *testing.T) {
	f := newBandwidthFixture(t)
	id := model.BuiltinLocalHostID
	hosts, err := f.s.BandwidthHosts(f.ctx)
	if err != nil || !slices.ContainsFunc(hosts, func(h BandwidthCandidate) bool { return h.ID == id && h.Transport == "local" }) {
		t.Fatal("本机没有使用独立带宽服务", err)
	}
	calls := 0
	f.s.bandwidthRun = func(_ context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
		calls++
		if op.Action != "detect" || op.Owner != "" || op.Kbps != 0 {
			t.Fatalf("识别操作越界 %+v", op)
		}
		if op.Interface == "missing" {
			return bandwidthResult{}, errors.New("fixture diagnostic")
		}
		return bandwidthResult{Interface: "ens5", Address: "192.0.2.41"}, nil
	}
	for key, channel := range map[string]string{id: "local", "other-a": "ssh"} {
		net, err := f.s.BandwidthNetwork(f.ctx, f.actor.ID, key, "")
		if err != nil || net.Transport != channel || net.Interface != "ens5" || len(net.BypassCIDRs) == 0 || net.ReadOnly {
			t.Fatal(net, err)
		}
	}
	for _, device := range []string{"lo", "x;pwd"} {
		if _, err := f.s.BandwidthNetwork(f.ctx, f.actor.ID, id, device); err != ErrBandwidthInput {
			t.Fatal(err)
		}
	}
	if _, err := f.s.BandwidthNetwork(f.ctx, f.actor.ID, "invisible", ""); err != ErrBandwidthTarget || calls != 2 {
		t.Fatal(err, calls)
	}
	if _, err := f.s.BandwidthNetwork(f.ctx, f.actor.ID, id, "missing"); err != ErrBandwidthDetect {
		t.Fatal(err)
	}
	t.Setenv("EDO_HOST_NETWORK_PREVIEW", "en0=192.0.2.40")
	net, err := f.s.BandwidthNetwork(f.ctx, f.actor.ID, id, "")
	if err != nil || !net.ReadOnly || net.Address != "192.0.2.40" || calls != 3 {
		t.Fatal(net, err)
	}
	f.s.bandwidthRun = nil
	if _, err = f.s.SaveBandwidth(f.ctx, f.actor.ID, id, fixedLimit(3)); err != ErrBandwidthReadOnly {
		t.Fatal(err)
	}
	if err = f.db.Create(&model.HostBandwidthBinding{HostID: id, PrimaryID: id, Fingerprint: "executor:" + id}).Error; err != nil {
		t.Fatal(err)
	}
	row := model.HostBandwidthPolicy{PrimaryID: id, ActorID: f.actor.ID, DepartmentID: f.actor.DepartmentID}
	if _, err = f.s.authorizeBandwidth(f.db.WithContext(f.ctx), row, []string{id}); err != nil {
		t.Fatal(err)
	}
	if err = f.db.Model(&model.HostBandwidthBinding{}).Where("host_id = ?", id).Update("fingerprint", "old-ssh").Error; err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.authorizeBandwidth(f.db.WithContext(f.ctx), row, []string{id}); !errors.Is(err, errBandwidthLegacy) {
		t.Fatal("不能接管旧 SSH 规则", err)
	}
}

func TestBandwidthManualValidation(t *testing.T) {
	for _, rate := range []int{1, 20, 100000} {
		in := fixedLimit(rate)
		if err := in.normalize("server"); err != nil || in.Members == nil {
			t.Fatalf("合法上限不应被拒绝 %+v %v", in, err)
		}
	}
	for _, in := range []BandwidthInput{fixedLimit(-1), fixedLimit(0), fixedLimit(100001),
		{Mode: "bogus", TotalMbps: 1},
		{Mode: bandwidthFixed, TotalMbps: 10, Members: []BandwidthMember{{HostID: "x", MaxMbps: 3}}},
		{Mode: bandwidthFixed, TotalMbps: 10, ReserveMbps: 1},
		{Mode: bandwidthFixed, TotalMbps: 10, MarginMbps: 2}} {
		if !errors.Is(in.normalize("server"), ErrBandwidthInput) {
			t.Fatalf("应拒绝跨模式配置 %+v", in)
		}
	}
	in := bandwidthExample()
	if err := in.normalize("primary"); err != nil || in.Mode != bandwidthShared {
		t.Fatal("未标注模式的旧请求应继续采用共享模式")
	}
}

// 同样的启用、在线调速、失败保留归属和撤销流程必须适用于任何主机。
func TestBandwidthManualLimitRoundTrip(t *testing.T) {
	for _, id := range []string{model.BuiltinLocalHostID, "other-a"} {
		t.Run(id, func(t *testing.T) {
			f := newBandwidthFixture(t)
			ctx := f.ctx
			var ops []string
			var offline bool
			f.s.bandwidthRun = func(_ context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
				if h.ID != id || op.Owner == "" {
					t.Errorf("执行目标错误 %s", h.ID)
				}
				ops = append(ops, fmt.Sprintf("%s/%d", op.Action, op.Kbps))
				if offline {
					return bandwidthResult{}, ErrBandwidthSSH
				}
				return bandwidthResult{Interface: "ens5", Identity: "net-" + id}, nil
			}
			step := func() *BandwidthView {
				t.Helper()
				if err := f.db.Model(&model.HostBandwidthPolicy{}).Where("primary_id = ?", id).Update("next_check", time.Now().Add(-time.Second)).Error; err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.bandwidthStep(ctx); err != nil {
					t.Fatal(err)
				}
				view, err := f.s.Bandwidth(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				return view
			}
			hosts, err := f.s.BandwidthHosts(ctx)
			if err != nil || !hasBandwidthCandidate(hosts, id, "") || len(ops) != 0 {
				t.Fatalf("读取目录异常 %v %+v", err, hosts)
			}
			in := fixedLimit(8)
			v, err := f.s.SaveBandwidth(ctx, f.actor.ID, id, in)
			if err != nil || v.Mode != bandwidthFixed || v.AppliedKbps != 0 || v.Interface != "ens5" || v.State != "pending" {
				t.Fatalf("固定限速预检失败 %v %+v", err, v)
			}
			hosts, err = f.s.BandwidthHosts(ctx)
			if err != nil || !hasBandwidthCandidate(hosts, id, id) {
				t.Fatalf("目录缺少固定策略 %v", err)
			}
			v = step()
			if v.State != "active" || v.AppliedKbps != 8000 || v.PrimaryKbps != nil || len(v.Members) != 0 {
				t.Fatalf("已下发上限不正确 %+v", v)
			}
			invalid := bandwidthExample()
			invalid.Members = invalid.Members[1:]
			invalid.Version = v.Version
			if _, err = f.s.SaveBandwidth(ctx, f.actor.ID, id, invalid); !errors.Is(err, ErrBandwidthTopology) {
				t.Fatalf("直接切换模式 %v", err)
			}
			in = v.BandwidthInput
			in.TotalMbps = 3
			v, err = f.s.SaveBandwidth(ctx, f.actor.ID, id, in)
			if err != nil || v.AppliedKbps != 8000 {
				t.Fatalf("不能冒充已经下发 %v %+v", err, v)
			}
			v = step()
			if v.AppliedKbps != 3000 || !slices.Equal(ops, []string{"probe/0", "apply/8000", "apply/3000"}) {
				t.Fatalf("调速错误 %+v %v", v, ops)
			}
			if _, err = f.s.SaveBandwidth(ctx, f.actor.ID, id, BandwidthInput{Version: v.Version}); err != nil {
				t.Fatal(err)
			}
			offline = true
			v = step()
			if v.State != "removing" || v.AppliedKbps != 3000 {
				t.Fatalf("撤销失败时误报 %+v", v)
			}
			offline = false
			v = step()
			if v.State != "disabled" || v.AppliedKbps != 0 || v.TotalMbps != 3 || v.Mode != bandwidthFixed {
				t.Fatalf("停用未清理 %+v", v)
			}
			hosts, err = f.s.BandwidthHosts(ctx)
			if err != nil || !hasBandwidthCandidate(hosts, id, "") {
				t.Fatalf("停用后未释放 %v", err)
			}
		})
	}
}

func TestBandwidthRolesAndDuplicateTransport(t *testing.T) {
	for _, pair := range [][2]string{{model.BuiltinLocalHostID, "other-b"}, {"other-b", model.BuiltinLocalHostID}} {
		primary, member := pair[0], pair[1]
		t.Run(primary, func(t *testing.T) {
			f := newBandwidthFixture(t)
			ctx := f.ctx
			var duplicate = true
			var calls []string
			f.s.bandwidthRun = func(_ context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				if h.ID == primary && op.Action != "sample" {
					t.Errorf("受保护主机被修改 %s", op.Action)
				}
				calls = append(calls, op.Action+"/"+h.ID)
				identity := h.ID
				if duplicate || h.ID == "spare" {
					identity = primary
				}
				return bandwidthResult{Interface: "eth0", Identity: identity}, nil
			}
			in := bandwidthExample()
			in.Members = []BandwidthMember{{HostID: member, MaxMbps: 10}}
			if _, err := f.s.SaveBandwidth(ctx, f.actor.ID, primary, in); !errors.Is(err, ErrBandwidthTarget) {
				t.Fatalf("同一主机不应担任两个角色 %v", err)
			}
			duplicate = false
			view, err := f.s.SaveBandwidth(ctx, f.actor.ID, primary, in)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.SaveBandwidth(ctx, f.actor.ID, "spare", fixedLimit(1)); !errors.Is(err, ErrBandwidthOccupied) {
				t.Fatalf("跨策略重复占用未阻止 %v", err)
			}
			hosts, err := f.s.BandwidthHosts(ctx)
			if err != nil || !hasBandwidthCandidate(hosts, primary, primary) || !hasBandwidthCandidate(hosts, member, primary) {
				t.Fatalf("候选未指向同一策略 %+v %v", hosts, err)
			}
			if _, err = f.s.bandwidthStep(ctx); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(calls, "apply/"+member) {
				t.Fatalf("限速规则没有正确下发 %v", calls)
			}
			// 保存旧版本格式再读取并停用，确保升级后不会把原来的受保护主机变成限速对象。
			if err = f.db.Exec("UPDATE host_bandwidth_policies SET data=data-'mode' WHERE primary_id=?", primary).Error; err != nil {
				t.Fatal(err)
			}
			old, err := f.s.Bandwidth(ctx, member)
			if err != nil || old.Mode != bandwidthShared || old.Version != view.Version {
				t.Fatalf("升级后丢失原策略 %v %+v", err, old)
			}
			if _, err = f.s.SaveBandwidth(ctx, f.actor.ID, primary, BandwidthInput{Version: view.Version}); err != nil {
				t.Fatal(err)
			}
			if _, err = f.s.bandwidthStep(ctx); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(calls, "remove/"+member) {
				t.Fatalf("清理未下发 %v", calls)
			}
		})
	}
}

func TestBandwidthDirectoryIncludesAllAuthorizedMembers(t *testing.T) {
	f := newBandwidthFixture(t)
	if _, err := f.s.SaveBandwidth(f.ctx, f.actor.ID, "primary", bandwidthExample()); err != nil {
		t.Fatal(err)
	}
	project := database.GlobalDefaultProjectID()
	scope := database.WithProjectResourceVisibility(f.ctx, database.ProjectResourceVisibility{ProjectID: project, Kind: "host", Table: "hosts"})
	if err := f.db.Create(&model.ProjectResourceExclusion{ID: "bw-access", ResourceKind: "host", ResourceID: "other-a", ProjectID: project, IsRemoved: true}).Error; err != nil {
		t.Fatal(err)
	}
	hosts, err := f.s.BandwidthHosts(scope)
	if err != nil || len(hosts) != 5 || !hasBandwidthCandidate(hosts, "other-a", "primary") || !hasBandwidthCandidate(hosts, "spare", "") || !hasBandwidthCandidate(hosts, model.BuiltinLocalHostID, "") {
		t.Fatalf("带宽目录应保留全部成员的关联信息 %v %+v", err, hosts)
	}
}
