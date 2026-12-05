//go:build !wasm

package indexeddb

import (
	"context"

	"github.com/tekkamanendless/googlecontactsfeed"
)

// SaveContactsToIndexedDB saves the contacts to the indexedDB.
func SaveContactsToIndexedDB(ctx context.Context, contacts []googlecontactsfeed.GoogleContact) error {
	return nil
}

func LoadContactsFromIndexedDB(ctx context.Context) ([]googlecontactsfeed.GoogleContact, error) {
	return nil, nil
}
