package gotero

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Params are the query parameters shared by Zotero's list endpoints. Zero
// values are omitted. Methods accept a nil *Params.
type Params struct {
	Limit          int
	Start          int
	Sort           string
	Direction      string
	Q              string
	QMode          string
	ItemType       string
	Tag            []string
	Since          int
	IncludeTrashed bool
	Include        []string
	Style          string
	Linkwrap       bool
	Locale         string
	ItemKey        []string
	CollectionKey  []string
	SearchKey      []string

	// IfModifiedSinceVersion makes a read conditional. It is sent as the
	// If-Modified-Since-Version header, not as a query parameter, and the call
	// returns ErrNotModified when nothing changed since that version. For a list
	// it is a library version, and only the first request of All, Collect and
	// FormatAll carries it. For Item it is the item's version. Zero sends nothing.
	IfModifiedSinceVersion int

	// Extra carries any parameter not modelled above.
	Extra url.Values
}

func (p *Params) values() url.Values {
	v := url.Values{}
	if p == nil {
		return v
	}
	setInt := func(k string, n int) {
		if n != 0 {
			v.Set(k, strconv.Itoa(n))
		}
	}
	setStr := func(k, s string) {
		if s != "" {
			v.Set(k, s)
		}
	}
	setList := func(k string, l []string) {
		if len(l) > 0 {
			v.Set(k, strings.Join(l, ","))
		}
	}
	setInt("limit", p.Limit)
	setInt("start", p.Start)
	setInt("since", p.Since)
	setStr("sort", p.Sort)
	setStr("direction", p.Direction)
	setStr("q", p.Q)
	setStr("qmode", p.QMode)
	setStr("itemType", p.ItemType)
	setStr("style", p.Style)
	setStr("locale", p.Locale)
	setList("include", p.Include)
	setList("itemKey", p.ItemKey)
	setList("collectionKey", p.CollectionKey)
	setList("searchKey", p.SearchKey)
	for _, t := range p.Tag {
		v.Add("tag", t)
	}
	if p.IncludeTrashed {
		v.Set("includeTrashed", "1")
	}
	if p.Linkwrap {
		v.Set("linkwrap", "1")
	}
	for k, vals := range p.Extra {
		for _, s := range vals {
			v.Add(k, s)
		}
	}
	return v
}

// header returns the headers p asks for, or nil when it asks for none.
func (p *Params) header() http.Header {
	if p == nil || p.IfModifiedSinceVersion <= 0 {
		return nil
	}
	return http.Header{"If-Modified-Since-Version": {strconv.Itoa(p.IfModifiedSinceVersion)}}
}
