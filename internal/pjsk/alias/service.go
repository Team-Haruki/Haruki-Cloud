package alias

import (
	"context"
	"slices"

	pjskdb "haruki-cloud/database/pjsk"
	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/internal/cluster"
)

func NewService(sekai *sekaiDB.Client, pjsk *pjskdb.Client, identity IdentityResolver) *Service {
	if sekai == nil || pjsk == nil {
		return nil
	}
	return &Service{
		sekai:    sekai,
		pjsk:     pjsk,
		identity: identity,
	}
}

func (s *Service) IsReady() bool {
	return s != nil && s.sekai != nil && s.pjsk != nil
}

func (s *Service) SetReadOnly(readOnly bool) {
	if s == nil {
		return
	}
	s.readOnly = readOnly
}

// AddChangeListener registers fn to run after every committed alias
// approval or deletion, after the listeners added before it. A nil fn is
// ignored.
func (s *Service) AddChangeListener(fn ChangeListener) {
	if s == nil || fn == nil {
		return
	}
	s.listenersMu.Lock()
	defer s.listenersMu.Unlock()
	s.onChange = append(s.onChange, fn)
}

func (s *Service) notifyChanged(ctx context.Context, changes []AliasChange) {
	if s == nil || len(changes) == 0 {
		return
	}
	s.listenersMu.RLock()
	listeners := slices.Clone(s.onChange)
	s.listenersMu.RUnlock()
	for _, listener := range listeners {
		listener(ctx, changes)
	}
}

func (s *Service) requireWritable() error {
	if s == nil {
		return cluster.ErrReadOnly
	}
	return cluster.EnsureWritable(s.readOnly)
}
