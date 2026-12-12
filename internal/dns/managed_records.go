package dnsmanager

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/libdns/libdns"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/model"
)

// 管理标记和本地指纹同时匹配才允许回收。不得用名称、通配符或整组覆盖代替精确删除。
type managedRecords struct {
	service         *Service
	binding         *model.ApplicationDomain
	provider        RecordProvider
	domain          *model.DNSDomain
	marker, address libdns.Record
}

func (s *Service) managed(ctx context.Context, b *model.ApplicationDomain, p model.DomainRegistrationPolicy) (*managedRecords, error) {
	d, provider, _, err := s.domainProvider(ctx, b.DomainID)
	if err != nil {
		return nil, err
	}
	if p.ProjectID != b.ProjectID || d.DepartmentID != b.DepartmentID || d.Account.DepartmentID != b.DepartmentID || p.DepartmentID != b.DepartmentID || !strings.HasSuffix(b.Name, "."+policyName(*d, p)) {
		return nil, ErrUnavailable
	}
	label := libdns.RelativeName(b.Name, d.Name)
	address, err := normalizeRecord(RecordInput{Name: label, Type: p.RecordType, Value: p.RecordValue, TTL: 300}, d.Name)
	if err != nil {
		return nil, err
	}
	marker := libdns.TXT{Name: "_edo." + label, Text: "edo-verification=" + b.ID, TTL: 5 * time.Minute}
	return &managedRecords{s, b, provider, d, marker, address}, nil
}

type recordPair struct{ marker, address libdns.Record }

func (m *managedRecords) read(ctx context.Context) (recordPair, error) {
	var pair recordPair
	records, err := m.provider.GetRecords(ctx, m.domain.Name+".")
	if err != nil {
		return pair, providerFailure(m.domain.Account.Provider, "managed_read", err)
	}
	for _, item := range records {
		rr := canonicalRR(item.RR(), m.domain.Name)
		switch rr.Name {
		case m.marker.RR().Name:
			expected := m.marker.RR()
			// PowerDNS 返回带引号的 TXT。只识别完整标记，指纹与删除仍使用厂商原始记录。
			if m.domain.Account.Provider == model.DNSProviderPowerDNS && rr.Data == strconv.Quote(expected.Data) {
				rr.Data = expected.Data
			}
			if pair.marker != nil || !sameRecordValue(rr, expected) {
				return pair, ErrChanged
			}
			pair.marker = item
		case m.address.RR().Name:
			if pair.address != nil {
				return pair, ErrChanged
			}
			pair.address = item
		}
	}
	return pair, nil
}
func (m *managedRecords) fingerprint(item libdns.Record) string {
	return recordID(canonicalRR(item.RR(), m.domain.Name))
}
func (m *managedRecords) matchesAddress(item libdns.Record) bool {
	got := canonicalRR(item.RR(), m.domain.Name)
	want := m.address.RR()
	if got.Type == "CNAME" {
		got.Data = strings.TrimSuffix(strings.ToLower(got.Data), ".")
		want.Data = strings.TrimSuffix(want.Data, ".")
	}
	return sameRecordValue(got, want)
}

func (m *managedRecords) ensure(ctx context.Context, publish bool) error {
	defer m.service.domainLock(m.domain.ID)()
	ctx, cancel := context.WithTimeout(ctx, 3*providerRequestTimeout)
	defer cancel()
	b := m.binding
	pair, err := m.read(ctx)
	if err != nil {
		return err
	}
	if b.MarkerID != "" && (pair.marker == nil || m.fingerprint(pair.marker) != b.MarkerID) {
		return ErrChanged
	}
	if pair.address != nil {
		// 厂商可能在写入成功后才超时。只有已持久化写入意图、唯一标记和完整指纹都匹配时才接续。
		if b.DNSPhase == "publishing" && pair.marker != nil && b.MarkerID != "" && b.RecordID == "" && m.fingerprint(pair.address) == m.fingerprint(m.address) {
			return m.published(ctx, pair.address)
		}
		if pair.marker == nil || b.MarkerID == "" || !m.matchesAddress(pair.address) || b.RecordID == "" || m.fingerprint(pair.address) != b.RecordID {
			return ErrChanged
		}
		return nil
	}
	if b.RecordID != "" {
		return ErrChanged
	}
	if pair.marker == nil {
		if publish {
			return ErrChanged
		}
		if err := m.start(ctx, "claiming"); err != nil {
			return err
		}
		if _, err = m.provider.AppendRecords(ctx, m.domain.Name+".", []libdns.Record{m.marker}); err != nil {
			return providerFailure(m.domain.Account.Provider, "managed_claim", err)
		}
		pair, err = m.read(ctx)
		if err != nil {
			return err
		}
		if pair.marker == nil || pair.address != nil {
			return ErrChanged
		}
	}
	if b.MarkerID == "" {
		b.MarkerID = m.fingerprint(pair.marker)
		b.DNSPhase = ""
		if err := m.service.checkpoint(ctx, b, map[string]any{"marker_id": b.MarkerID, "dns_phase": ""}); err != nil {
			return err
		}
	}
	if !publish {
		return nil
	}
	if err := m.start(ctx, "publishing"); err != nil {
		return err
	}
	created, err := m.provider.AppendRecords(ctx, m.domain.Name+".", []libdns.Record{m.address})
	if err != nil {
		return providerFailure(m.domain.Account.Provider, "managed_publish", err)
	}
	if len(created) == 1 && m.matchesAddress(created[0]) {
		b.RecordID = m.fingerprint(created[0])
		if err := m.service.checkpoint(ctx, b, map[string]any{"record_id": b.RecordID}); err != nil {
			return err
		}
	}
	pair, err = m.read(ctx)
	if err != nil {
		return err
	}
	if pair.marker == nil || m.fingerprint(pair.marker) != b.MarkerID || pair.address == nil || !m.matchesAddress(pair.address) {
		return ErrChanged
	}
	return m.published(ctx, pair.address)
}

func (m *managedRecords) start(ctx context.Context, phase string) error {
	m.binding.DNSPhase = phase
	return m.service.checkpoint(ctx, m.binding, map[string]any{"dns_phase": phase})
}

func (m *managedRecords) published(ctx context.Context, item libdns.Record) error {
	b := m.binding
	b.DNSPhase = ""
	b.RecordID = m.fingerprint(item)
	return m.service.checkpoint(ctx, b, map[string]any{"record_id": b.RecordID, "dns_phase": ""})
}

func (m *managedRecords) cleanup(ctx context.Context) error {
	defer m.service.domainLock(m.domain.ID)()
	ctx, cancel := context.WithTimeout(ctx, 5*providerRequestTimeout)
	defer cancel()
	b := m.binding
	pair, err := m.read(ctx)
	if err != nil {
		return err
	}
	if pair.marker == nil {
		if pair.address == nil || b.RecordID == "" {
			return nil
		}
		return ErrChanged
	}
	if b.MarkerID != "" && m.fingerprint(pair.marker) != b.MarkerID {
		return ErrChanged
	}
	if pair.address != nil && b.DNSPhase == "publishing" && b.RecordID == "" {
		if b.MarkerID == "" || m.fingerprint(pair.address) != m.fingerprint(m.address) {
			return ErrChanged
		}
		b.RecordID = m.fingerprint(pair.address)
	}
	if pair.address != nil && b.RecordID != "" {
		if m.fingerprint(pair.address) != b.RecordID || !m.matchesAddress(pair.address) {
			return ErrChanged
		}
		if _, err = m.provider.DeleteRecords(ctx, m.domain.Name+".", []libdns.Record{pair.address}); err != nil {
			return providerFailure(m.domain.Account.Provider, "managed_release", err)
		}
		pair, err = m.read(ctx)
		if err != nil {
			return err
		}
		if pair.address != nil || pair.marker == nil || m.fingerprint(pair.marker) != b.MarkerID {
			return ErrChanged
		}
	}
	if _, err = m.provider.DeleteRecords(ctx, m.domain.Name+".", []libdns.Record{pair.marker}); err != nil {
		return providerFailure(m.domain.Account.Provider, "managed_unclaim", err)
	}
	pair, err = m.read(ctx)
	if err != nil {
		return err
	}
	if pair.marker != nil {
		return ErrChanged
	}
	return nil
}

func (s *Service) managedNames(ctx context.Context, d *model.DNSDomain) (map[string]bool, error) {
	var names []string
	if err := s.db.WithContext(ctx).Table("application_domains").Where("domain_id = ?", d.ID).Pluck("name", &names).Error; err != nil {
		return nil, err
	}
	result := make(map[string]bool, len(names)*3)
	for _, name := range names {
		relative := libdns.RelativeName(name, d.Name)
		result[relative] = true
		result["_edo."+relative] = true
		result["_acme-challenge."+relative] = true
	}
	// DNS 区域按部门共享，验证记录保护需要覆盖同一区域的其他项目。
	var certNames []string
	if err := s.db.WithContext(ctx).Table("domain_certificates").Where("domain_id = ?", d.ID).Pluck("name", &certNames).Error; err != nil {
		return nil, err
	}
	for _, name := range certNames {
		result[libdns.RelativeName("_acme-challenge."+strings.TrimPrefix(name, "*."), d.Name)] = true
	}
	return result, nil
}

func (s *Service) protect(ctx context.Context, d *model.DNSDomain, name string) error {
	names, err := s.managedNames(ctx, d)
	if err != nil {
		return err
	}
	if names[name] {
		return ErrProtected
	}
	return nil
}

func checkZoneFree(tx *gorm.DB, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	var n int64
	if err := tx.Table("domain_certificates").Where("domain_id IN ?", ids).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrCertificateInUse
	}
	if err := tx.Table("domain_registration_policies").Where("domain_id IN ? AND enabled = ?", ids, true).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrInUse
	}
	if err := tx.Table("application_domains").Where("domain_id IN ?", ids).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrInUse
	}
	return nil
}
func (s *Service) changeZone(ctx context.Context, id string, discard bool, mutate func(*gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d model.DNSDomain
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("uuid = ?", id).Take(&d).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDomainNotFound
			}
			return err
		}
		if err := checkZoneFree(tx, []string{id}); err != nil {
			return err
		}
		if discard {
			if err := tx.Delete(&model.DomainRegistrationPolicy{}, "domain_id = ?", id).Error; err != nil {
				return err
			}
		}
		return mutate(tx)
	})
}
