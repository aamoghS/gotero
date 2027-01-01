package zotero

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
