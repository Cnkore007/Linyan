//go:build !darwin || !cgo

package keychain

type unavailableStore struct{}

func New(_ string) Store                            { return unavailableStore{} }
func (unavailableStore) Available() bool            { return false }
func (unavailableStore) Get(string) (string, error) { return "", ErrUnavailable }
func (unavailableStore) Put(string, string) error   { return ErrUnavailable }
func (unavailableStore) Delete(string) error        { return ErrUnavailable }
