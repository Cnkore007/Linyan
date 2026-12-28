package modelsettings

// ActivateLocal preserves credentials and refuses to replace a concurrent choice.
func (s *Service) ActivateLocal(previous, tested Local) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Mode != ModeOffline || s.state.Local != previous || tested.Model == "" || (previous.Model != "" && previous != tested) {
		return ErrInvalidSettings
	}
	next := s.state
	next.Mode = ModeLocal
	next.Local = tested
	next, err := normalize(next)
	if err != nil {
		return err
	}
	if err = writeSettings(s.path, next); err != nil {
		return err
	}
	s.state = next
	s.invalidateComparisonLocked()
	s.applyLocked()
	return nil
}
