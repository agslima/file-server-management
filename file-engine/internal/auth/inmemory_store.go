package auth

import "context"

type InMemoryACLStore struct{ data map[string][]ACL }

func NewInMemoryACLStore() *InMemoryACLStore { return &InMemoryACLStore{data: map[string][]ACL{}} }

func (s *InMemoryACLStore) GetACLs(ctx context.Context, p string) ([]ACL, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.data[p], nil
}

func (s *InMemoryACLStore) SetACL(ctx context.Context, a ACL) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.data[a.Path] = append(s.data[a.Path], a)
	return nil
}
