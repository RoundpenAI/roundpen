package assistant

import (
	"context"
	"errors"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/policy"
)

// ExecutionAssistant binds legacy requests without an assistant to the owner's
// system assistant. A disabled or unsupported identity cannot fall back to the user.
func (s *Store) ExecutionAssistant(ctx context.Context, owner, id string) (*Assistant, error) {
	var a *Assistant
	var err error
	if id == "" {
		a, err = s.EnsureSystem(ctx, owner)
	} else {
		a, err = s.Get(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	if err := a.CanExecute(owner); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Assistant) CanExecute(owner string) error {
	if a == nil || owner == "" || a.UserID != owner || a.Status != StatusActive {
		return errors.New("assistant unavailable for this user")
	}
	if a.IdentityMode != IdentityProxyUser {
		return errors.New("independent account is not connected; select proxy user explicitly")
	}
	return nil
}

func (s *Store) ExecutionPolicy(sessions *agentsession.Store, git policy.GitProxy) policy.Loader {
	return func(ctx context.Context, owner, sessionID string) (*policy.Profile, error) {
		sess, err := sessions.Get(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		if sess.UserID != owner || sess.Status != "active" {
			return nil, errors.New("session unavailable for this user")
		}
		a, err := s.ExecutionAssistant(ctx, owner, sess.AssistantID)
		if err != nil {
			return nil, err
		}
		p := policyProfile(a)
		p.GitProxy = git
		return p, nil
	}
}
