// Package keychain stores secrets through the platform credential store.
package keychain

import "errors"

var (
	ErrNotFound    = errors.New("credential not found")
	ErrUnavailable = errors.New("system keychain unavailable")
)

// Store manages secrets scoped to one application service.
type Store interface {
	Available() bool
	Get(account string) (string, error)
	Put(account, value string) error
	Delete(account string) error
}
