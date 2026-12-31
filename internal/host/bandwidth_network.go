package host

import (
	"context"
	"errors"
	"os"
	"strings"

	"edo/internal/model"
)

// BandwidthNetwork 仅返回所选出口和限速例外，不返回登录地址、凭据、内核标识或其他网卡。
type BandwidthNetwork struct {
	Interface   string   `json:"interface"`
	Address     string   `json:"address"`
	Transport   string   `json:"transport"`
	BypassCIDRs []string `json:"bypass_cidrs"`
	ReadOnly    bool     `json:"read_only,omitempty"`
}

// 检测不修改策略，启用时仍须对最终目标重新预检。
func (s *Service) BandwidthNetwork(ctx context.Context, actor, id, device string) (*BandwidthNetwork, error) {
	network, err := s.readBandwidthNetwork(ctx, actor, id, strings.TrimSpace(device))
	if err != nil {
		return nil, bandwidthError(ctx, id, "host_bandwidth_network", err)
	}
	return network, nil
}

func (s *Service) readBandwidthNetwork(ctx context.Context, actor, id, device string) (*BandwidthNetwork, error) {
	if device != "" && !validBandwidthDevice(device) {
		return nil, ErrBandwidthInput
	}
	db := s.db.WithContext(ctx)
	hosts, err := bandwidthTargets(db, []string{id}, false)
	if err != nil {
		return nil, err
	}
	h := hosts[id]
	if err = bandwidthAuthorized(ctx, db, actor, h.DepartmentID); err != nil {
		return nil, err
	}
	result, readOnly, err := s.detectBandwidthNetwork(ctx, h, device)
	if err != nil {
		return nil, errors.Join(ErrBandwidthDetect, err)
	}
	if !result.validFor(bandwidthOperation{Action: "detect", Interface: device}) {
		return nil, ErrBandwidthDetect
	}
	return &BandwidthNetwork{
		Interface: result.Interface, Address: result.Address, Transport: bandwidthTransport(h),
		BypassCIDRs: bandwidthBypassCIDRs(), ReadOnly: readOnly,
	}, nil
}

func (s *Service) detectBandwidthNetwork(ctx context.Context, h model.Host, device string) (bandwidthResult, bool, error) {
	// 非 Linux 主机仅显示原生启动工具识别的出口，不把 Docker 虚拟机的接口当成宿主机。
	if isBuiltinLocalHost(h) {
		if preview, ok := os.LookupEnv("EDO_HOST_NETWORK_PREVIEW"); ok {
			name, addr, valid := strings.Cut(preview, "=")
			if !valid || !validBandwidthDevice(name) || device != "" && name != device {
				return bandwidthResult{}, true, ErrBandwidthReadOnly
			}
			return bandwidthResult{Interface: name, Address: addr}, true, nil
		}
	}
	result, err := s.bandwidthRemote(ctx, h, bandwidthOperation{Action: "detect", Interface: device})
	return result, false, err
}
