package zotero

import (
	"context"
	"errors"
	"net/url"
)

// Group is a group the user belongs to.
type Group struct {
	ID      int       `json:"id"`
	Version int       `json:"version"`
	Links   Links     `json:"links"`
	Data    GroupData `json:"data"`
}

// GroupData describes a group.
type GroupData struct {
	ID             int    `json:"id"`
	Version        int    `json:"version"`
	Name           string `json:"name"`
	Owner          int    `json:"owner"`
	Type           string `json:"type"`
	Description    string `json:"description"`
	URL            string `json:"url"`
	LibraryEditing string `json:"libraryEditing"`
	LibraryReading string `json:"libraryReading"`
	FileEditing    string `json:"fileEditing"`
	Admins         []int  `json:"admins"`
	Members        []int  `json:"members"`
}

// Groups lists the groups the user belongs to. User libraries only.
func (c *Client) Groups(p *Params) List[Group] {
	if c.lib.Type != UserLibrary {
		return List[Group]{err: ErrNotUserLib}
	}
	return listAt[Group](c, p, "groups")
}

// KeyInfo describes an API key and what it may access.
type KeyInfo struct {
	Key      string `json:"key"`
	UserID   int    `json:"userID"`
	Username string `json:"username"`
	// DisplayName is the account's real name, and is often empty.
	DisplayName string    `json:"displayName"`
	Access      KeyAccess `json:"access"`
}

// KeyAccess is the permission set of an API key.
type KeyAccess struct {
	User   KeyPermissions            `json:"user"`
	Groups map[string]KeyPermissions `json:"groups"`
}

// KeyPermissions are the rights a key has on one library.
type KeyPermissions struct {
	Library bool `json:"library"`
	Files   bool `json:"files"`
	Notes   bool `json:"notes"`
	Write   bool `json:"write"`
}

// KeyInfo returns the permissions of key, or of the client's own key when key
// is empty. A key you pass in is never logged.
func (c *Client) KeyInfo(ctx context.Context, key string) (KeyInfo, error) {
	path := "/keys/current"
	switch {
	case key != "":
		if err := checkKeys(key); err != nil {
			return KeyInfo{}, errors.New("zotero: invalid API key")
		}
		path = "/keys/" + url.PathEscape(key)
	case !c.apiKey.Set():
		return KeyInfo{}, errors.New("zotero: no API key to inspect")
	}
	return getAs[KeyInfo](ctx, c, path, nil)
}
