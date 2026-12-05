//go:build wasm

package indexeddb

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/hack-pad/hackpadfs"
	"github.com/hack-pad/hackpadfs/indexeddb"
	"github.com/tekkamanendless/googlecontactsfeed"
)

const idConstant = "id-constant-1" // Change this if you want to reset the indexedDB.

// SaveContactsToIndexedDB saves the contacts to indexedDB.
func SaveContactsToIndexedDB(ctx context.Context, contacts []googlecontactsfeed.GoogleContact) error {
	feed := googlecontactsfeed.ContactFeed{
		ID:                     idConstant,
		Entries:                contacts,
		OpenSearchTotalResults: len(contacts),
		OpenSearchStartIndex:   0,
		OpenSearchItemsPerPage: len(contacts),
	}
	jsonContents, err := json.Marshal(feed)
	if err != nil {
		return fmt.Errorf("failed to marshal contacts: %w", err)
	}
	indexedDBFS, err := indexeddb.NewFS(ctx, "contacts", indexeddb.Options{})
	if err != nil {
		return fmt.Errorf("failed to create indexedDBFS: %w", err)
	}
	indexedDBFS.Remove("contacts.json")
	f, err := hackpadfs.Create(indexedDBFS, "contacts.json")
	if err != nil {
		return fmt.Errorf("failed to open contacts.json: %w", err)
	}
	defer f.Close()

	_, err = hackpadfs.WriteFile(f, jsonContents)
	if err != nil {
		return fmt.Errorf("failed to write contacts.json: %w", err)
	}
	return nil
}

// LoadContactsFromIndexedDB loads the contacts from indexedDB.
func LoadContactsFromIndexedDB(ctx context.Context) ([]googlecontactsfeed.GoogleContact, error) {
	indexedDBFS, err := indexeddb.NewFS(ctx, "contacts", indexeddb.Options{})
	if err != nil {
		return nil, fmt.Errorf("failed to create indexedDBFS: %w", err)
	}

	jsonContents, err := hackpadfs.ReadFile(indexedDBFS, "contacts.json")
	if err != nil {
		return nil, fmt.Errorf("failed to read contacts.json: %w", err)
	}
	var feed googlecontactsfeed.ContactFeed
	err = json.Unmarshal(jsonContents, &feed)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal contacts: %w", err)
	}

	if feed.ID != idConstant {
		return nil, nil
	}

	return feed.Entries, nil
}
