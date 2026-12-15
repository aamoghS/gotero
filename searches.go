package gotero

// Search is a saved search.
type Search struct {
	Key     string      `json:"key"`
	Version int         `json:"version"`
	Library LibraryInfo `json:"library"`
	Links   Links       `json:"links"`
	Data    SearchData  `json:"data"`
}

// SearchData holds a saved search's name and conditions.
type SearchData struct {
	Key        string            `json:"key,omitempty"`
	Version    int               `json:"version,omitempty"`
	Name       string            `json:"name"`
	Conditions []SearchCondition `json:"conditions"`
}

// SearchCondition is one clause of a saved search.
type SearchCondition struct {
	Condition string `json:"condition"`
	Operator  string `json:"operator"`
	Value     string `json:"value"`
}

// Searches lists saved searches.
func (c *Client) Searches(p *Params) List[Search] { return listAt[Search](c, p, "searches") }
